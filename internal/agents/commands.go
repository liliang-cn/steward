package agents

import (
	"context"
	"log"
	"strings"

	"github.com/liliang-cn/agent-go/v3/pkg/agent"

	"github.com/liliang-cn/steward/internal/cmdcheck"
	"github.com/liliang-cn/steward/internal/knowledge"
)

func commandProblems(ctx context.Context, store *knowledge.Store, answer string) []cmdcheck.Problem {
	if store == nil || !strings.Contains(answer, "`") {
		return nil
	}
	c, err := store.CommandChecker(ctx)
	if err != nil {
		log.Printf("[steward] commands in the answer were not checked: %v", err)
		return nil
	}
	return c.Check(answer)
}

// CommandNote is the warning to append to an answer that still holds commands the
// ingested help does not have, or "". The model was already sent back once to fix
// them (see registerCommandLint), and this does not depend on it.
func CommandNote(ctx context.Context, store *knowledge.Store, answer string) string {
	problems := commandProblems(ctx, store, answer)
	if len(problems) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n**Warning: these commands do not match the program's own help. Do not run them as written.**\n")
	for _, p := range problems {
		b.WriteString("- " + p.String() + "\n")
	}
	return b.String()
}

// registerCommandLint sends an answer back once when it holds a command the
// program's help does not have. Only once: the retries are shared with the red-line
// wall, which must not run out of them over a misspelt option.
func registerCommandLint(svc *agent.Service, store *knowledge.Store) {
	svc.RegisterOutputLint(agent.LintFunc{
		NameValue: "commands_exist",
		Fn: func(text string, lc agent.LintContext) (bool, string) {
			if lc.RetryCount > 0 {
				return true, ""
			}
			problems := commandProblems(context.Background(), store, text)
			if len(problems) == 0 {
				return true, ""
			}
			var b strings.Builder
			b.WriteString("Your answer has commands that will not run, according to the program's own help:\n")
			for _, p := range problems {
				b.WriteString("- " + p.String() + "\n")
			}
			b.WriteString("Write the whole answer again with these corrected. Look the command up with knowledge_search if you are not sure. If no such command exists, say how else to do it, " +
				"or leave it out. A command you only quote to say that it is wrong may stay. Do not mention this correction.")
			return false, b.String()
		},
	})
}
