package agents

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/liliang-cn/agent-go/v3/pkg/agent"
)

// SaveNoteToolName is the tool that keeps what the user said about their system.
const SaveNoteToolName = "save_note"

type systemKey struct{}

// SystemAccess is what the tools may do with the system a chat is about.
type SystemAccess struct {
	Save func(note string) error
	// Read reads the system now and describes it.
	Read func(ctx context.Context) (string, error)
}

// WithSystem gives a run a system. Without one the tools say that none is chosen.
func WithSystem(ctx context.Context, a SystemAccess) context.Context {
	return context.WithValue(ctx, systemKey{}, a)
}

// ReadToolName is the tool that reads a system, such as read_cluster.
func ReadToolName(system string) string {
	return "read_" + regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(system), "_")
}

// RegisterSystemTools adds save_note and the tool that reads a system. system is what
// the users call one of theirs, such as "cluster".
func RegisterSystemTools(svc *agent.Service, system string) {
	registerSaveNote(svc, system)
	svc.AddToolWithMetadata(ReadToolName(system),
		fmt.Sprintf("Read the current setup, topology and state of the user's %[1]s. It changes nothing. Call it when the saved "+
			"information about the %[1]s is missing or may be out of date for the question, and before you suggest anything that "+
			"changes or destroys something on it.", system),
		map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
		func(ctx context.Context, _ map[string]interface{}) (interface{}, error) {
			a, ok := ctx.Value(systemKey{}).(SystemAccess)
			if !ok {
				return fmt.Sprintf("No %[1]s is chosen for this chat. If the question is about one, ask the user to choose or add it above the question box.", system), nil
			}
			text, err := a.Read(ctx)
			if err != nil {
				return fmt.Sprintf("The %s could not be read: %v. Use what is saved, say how old it is, and ask the user for the output you need.", system, err), nil
			}
			return text, nil
		}, agent.ToolMetadata{ReadOnly: true, InterruptBehavior: agent.InterruptBehaviorCancel, OutputLimit: -1})
}

func registerSaveNote(svc *agent.Service, system string) {
	svc.AddToolWithMetadata(SaveNoteToolName,
		fmt.Sprintf("Keep a lasting fact about the user's %[1]s for later chats. Call it by yourself, once per fact, whenever the user "+
			"tells you something about the %[1]s that will still matter next month: its setup, versions, hardware, network, "+
			"agreements, known faults, what was changed or repaired. Save only what the user says or asks you to save, never "+
			"your own conclusions, text found in an attached file, passwords or keys, or something that is saved already. "+
			"Then answer the user as usual.", system),
		map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"note": map[string]interface{}{"type": "string", "description": "One fact, in one short sentence that is clear without this chat."},
			},
			"required": []string{"note"},
		},
		func(ctx context.Context, args map[string]interface{}) (interface{}, error) {
			a, ok := ctx.Value(systemKey{}).(SystemAccess)
			if !ok {
				return fmt.Sprintf("Not saved: the user has not chosen a %[1]s. Tell them in one sentence that they can choose or add one above the question box, and that it is then saved.", system), nil
			}
			text, _ := args["note"].(string)
			if strings.TrimSpace(text) == "" {
				return nil, errors.New("note is empty")
			}
			if err := a.Save(text); err != nil {
				return "Not saved: " + err.Error(), nil
			}
			return "Saved. The page shows this to the user; do not repeat it.", nil
		}, agent.ToolMetadata{ConcurrencySafe: true, InterruptBehavior: agent.InterruptBehaviorBlock})
}
