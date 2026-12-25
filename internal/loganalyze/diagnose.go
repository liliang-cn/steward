package loganalyze

import (
	"context"
	"errors"
	"regexp"
)

// ErrNoFindings is returned by Diagnose for a report with no problems in it.
// It does not mean the logs are healthy: check FilesScanned.
var ErrNoFindings = errors.New("no findings to diagnose")

// diagnoseTop is how many problems, most severe first, the model is shown.
const diagnoseTop = 10

const diagnosePrompt = "You are triaging a log/diagnostic bundle. Below is a de-duplicated digest of " +
	"the problems found (most severe first). Use knowledge_search to ground your " +
	"analysis in the source code and docs. Identify the most likely root cause, " +
	"explain the evidence, and give safe, ordered recovery steps. Never present a " +
	"destructive command as a runnable one-liner without an explicit confirmation gate.\n\n"

// Diagnose asks a model for the root cause of the report's top problems. ask
// sends one prompt and returns the answer.
//
// It is the only place a report becomes a prompt, so that names are hidden from
// the model and restored in its answer whoever the caller is.
func (r *Report) Diagnose(ctx context.Context, domainHosts []*regexp.Regexp, ask func(ctx context.Context, prompt string) (string, error)) (string, error) {
	if len(r.Groups) == 0 {
		return "", ErrNoFindings
	}
	brief, aliases := r.ForModel(diagnoseTop, domainHosts)
	answer, err := ask(ctx, diagnosePrompt+brief)
	if err != nil {
		return "", err
	}
	return aliases.Restore(answer), nil
}
