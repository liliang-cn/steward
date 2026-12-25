package agents

import "strings"

// Unshown reports whether what was streamed has to be replaced by final, the whole
// answer. Either final never came, only a preamble did; or the answer came twice: a
// model may write it out and then write it again, in slightly other words, as the
// argument of the call that ends its turn. A short preamble before final may stay.
func Unshown(streamed, final string) bool {
	final = strings.TrimSpace(final)
	if final == "" {
		return false
	}
	i := strings.LastIndex(streamed, final)
	if i < 0 {
		return true
	}
	// A final that is only a word or a line may well be part of a longer answer.
	const answer = 200
	return len(final) >= answer && len(strings.TrimSpace(streamed[:i])) >= len(final)/2
}
