package loganalyze

import (
	"fmt"
	"maps"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
)

// Two different things leave a customer's bundle, and they are treated differently.
//
// A SECRET is useless to a diagnosis and harmful anywhere, so scrub removes it
// before a finding is stored: no report, API response or prompt ever holds it.
//
// A NAME (host, address) is what makes a finding readable to the engineer, but
// an outside model needs only to tell one from another. ForModel swaps names for
// stable placeholders, and Aliases.Restore puts them back in the answer.

const redacted = "[REDACTED]"

const secretWord = `(?:password|passwd|passphrase|secret|token|api[_-]?key|access[_-]?key|secret[_-]?key|private[_-]?key|encryption[_-]?key|credentials?)`

// secretPatterns are product-independent. Group 1 is the value removed.
var secretPatterns = []*regexp.Regexp{
	// Authorization: Bearer xyz
	regexp.MustCompile(`(?i)\bauthorization["']?\s*[:=]\s*["']?((?:(?:basic|bearer|digest|token)\s+)?[^\s"',]+)`),
	regexp.MustCompile(`(?i)\bbearer\s+([A-Za-z0-9._~+/=-]{16,})`),
	// password=x, "password": "x", APP_SECRET: x. The key must END in the
	// secret word (or a _suffix): "TokenExpiredException: reason" is a message.
	regexp.MustCompile(`(?i)` + secretWord + `(?:[_-]\w+)?["']?\s*[:=]\s*("[^"]*"|'[^']*'|[^\s,;}\]&"']+)`),
	// secret "x"
	regexp.MustCompile(`(?i)` + secretWord + `\s+("[^"]+"|'[^']+')`),
	// --password x
	regexp.MustCompile(`(?i)--[\w-]*` + secretWord + `\s+([^\s"'-]\S*)`),
	// scheme://user:x@host
	regexp.MustCompile(`://[^/\s:@]*:([^@\s/]+)@`),
	// Tokens recognizable by shape alone.
	regexp.MustCompile(`\b(eyJ[\w-]+\.[\w-]+\.[\w-]+)`),
	regexp.MustCompile(`\b((?:AKIA|ASIA)[0-9A-Z]{16})\b`),
}

// scrub removes group 1 of every generic and domain secret pattern from s.
func scrub(s string, domainSecrets []*regexp.Regexp) string {
	for _, set := range [][]*regexp.Regexp{secretPatterns, domainSecrets} {
		for _, re := range set {
			s = replaceGroup1(s, re)
		}
	}
	return s
}

func replaceGroup1(s string, re *regexp.Regexp) string {
	locs := re.FindAllStringSubmatchIndex(s, -1)
	if locs == nil {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range locs {
		if len(m) < 4 || m[2] < last {
			continue
		}
		b.WriteString(s[last:m[2]])
		b.WriteString(redacted)
		last = m[3]
	}
	b.WriteString(s[last:])
	return b.String()
}

var (
	reIPv4 = regexp.MustCompile(`\d{1,3}(?:\.\d{1,3}){3}`)
	reIPv6 = regexp.MustCompile(`(?i)[0-9a-f]*:[0-9a-f:]*:[0-9a-f:]*(?:\d{1,3}(?:\.\d{1,3}){3})?`)
	reMAC  = regexp.MustCompile(`(?i)\b[0-9a-f]{2}(?::[0-9a-f]{2}){5}\b`)
	reMail = regexp.MustCompile(`(?i)\b[a-z0-9._%+-]+@[a-z0-9-]+(?:\.[a-z0-9-]+)+\b`)
	// backup@home.target is a systemd unit, not an address.
	reUnit = regexp.MustCompile(`\.(?:service|target|socket|timer|mount|device|slice|scope|path|swap)$`)
	// A closed suffix list: Java packages and file names are dotted words too.
	reFQDN = regexp.MustCompile(`(?i)\b(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.)+(?:com|net|org|local|localdomain|lan|internal|intranet|intra|corp|home|de|at)\b`)

	// The host field of a syslog line, and the host in a sosreport's file name.
	hostPatterns = []*regexp.Regexp{
		regexp.MustCompile(`^[A-Z][a-z]{2}\s+\d{1,2}\s+\d{2}:\d{2}:\d{2}\s+([\w.-]+)\s+[^\s:]+:`),
		regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T[\d:.]+(?:Z|[+-]\d{2}:?\d{2})?\s+([\w.-]+)\s+[^\s:]+:`),
		regexp.MustCompile(`^sosreport-([^/]+?)(?:-\d+)?-\d{4}-\d{2}-\d{2}-`),
	}
	reAlias = regexp.MustCompile(`\banon-(?:host|ip|mac|mail)-\d+\b`)
)

// notHosts are words a host pattern can land on that identify nobody.
var notHosts = map[string]bool{"localhost": true, "kernel": true, "unknown": true, "none": true, "null": true}

// Aliases maps the placeholders a model was shown to what they stand for.
type Aliases struct {
	mu     sync.Mutex
	byReal map[string]string
	byName map[string]string
	count  map[string]int
	names  map[string]bool // every learned host name
	hosts  *regexp.Regexp  // matches them; nil when there are none
}

func newAliases() *Aliases {
	return &Aliases{byReal: map[string]string{}, byName: map[string]string{}, count: map[string]int{}, names: map[string]bool{}}
}

// AliasNote explains the placeholders to the model.
const AliasNote = "Names like anon-host-1 or anon-ip-1 stand for real hosts and addresses; the same " +
	"placeholder is always the same one. Use them unchanged in your answer, and write each one out in full, " +
	"also in a list: never anon-host-1/2/3."

func (a *Aliases) of(kind, real string) string {
	if p, ok := a.byReal[real]; ok {
		return p
	}
	a.count[kind]++
	p := fmt.Sprintf("anon-%s-%d", kind, a.count[kind])
	a.byReal[real], a.byName[p] = p, real
	return p
}

// Restore replaces placeholders in s with the real names. Unknown ones stay.
func (a *Aliases) Restore(s string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return reAlias.ReplaceAllStringFunc(s, func(p string) string {
		if real, ok := a.byName[p]; ok {
			return real
		}
		return p
	})
}

// learn adds the host names in the given texts, longest first so that a name
// containing another is replaced whole.
func (a *Aliases) learn(texts []string, patterns []*regexp.Regexp) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, t := range texts {
		for _, re := range patterns {
			for _, m := range re.FindAllStringSubmatch(t, -1) {
				if len(m) < 2 {
					continue
				}
				n := m[1]
				if len(n) < 2 || notHosts[strings.ToLower(n)] || !strings.ContainsAny(strings.ToLower(n), "abcdefghijklmnopqrstuvwxyz") {
					continue
				}
				a.names[n] = true
			}
		}
	}
	if len(a.names) == 0 {
		return
	}
	names := slices.Sorted(maps.Keys(a.names))
	sort.SliceStable(names, func(i, j int) bool { return len(names[i]) > len(names[j]) })
	for i, n := range names {
		names[i] = regexp.QuoteMeta(n)
	}
	a.hosts = regexp.MustCompile(`\b(?:` + strings.Join(names, "|") + `)\b`)
}

func (a *Aliases) hide(s string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	s = reMail.ReplaceAllStringFunc(s, func(m string) string {
		if reUnit.MatchString(m) {
			return m
		}
		return a.of("mail", m)
	})
	s = reMAC.ReplaceAllStringFunc(s, func(m string) string { return a.of("mac", m) })
	s = replaceDelimited(s, reIPv6, a.address)
	s = replaceDelimited(s, reIPv4, a.address)
	s = replaceDelimited(s, reFQDN, func(m string) string { return a.of("host", m) })
	if a.hosts != nil {
		s = a.hosts.ReplaceAllStringFunc(s, func(m string) string { return a.of("host", m) })
	}
	return s
}

// address returns a placeholder for a real address and anything else unchanged.
func (a *Aliases) address(m string) string {
	tail := ""
	ip, err := netip.ParseAddr(m)
	if err != nil && strings.HasSuffix(m, ":") { // "peer fe80::1: timeout"
		m, tail = m[:len(m)-1], ":"
		ip, err = netip.ParseAddr(m)
	}
	if err != nil || ip.IsLoopback() || ip.IsUnspecified() {
		return m + tail
	}
	return a.of("ip", m) + tail
}

// replaceDelimited replaces matches that are not part of a longer word: the
// "d::f" in std::foo is no address and the "java.net" in java.net.X no host.
func replaceDelimited(s string, re *regexp.Regexp, fn func(string) string) string {
	word := func(c byte) bool {
		return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	}
	var b strings.Builder
	last := 0
	for _, m := range re.FindAllStringIndex(s, -1) {
		if m[0] > 0 && (word(s[m[0]-1]) || s[m[0]-1] == '.') {
			continue
		}
		if m[1] < len(s) && (word(s[m[1]]) || s[m[1]] == '.' && m[1]+1 < len(s) && word(s[m[1]+1])) {
			continue
		}
		b.WriteString(s[last:m[0]])
		b.WriteString(fn(s[m[0]:m[1]]))
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

// ForModel is Brief for a prompt: host names, IP and MAC addresses and e-mail
// addresses are replaced by placeholders. Pass the model's answer through
// Restore. domainHosts are the product's own patterns for host names (group 1).
//
// A name is hidden only if some pattern recognizes it somewhere in the report;
// resource, volume and customer names inside messages are not detected.
func (r *Report) ForModel(n int, domainHosts []*regexp.Regexp) (string, *Aliases) {
	a := newAliases()
	brief := r.brief(a, n, domainHosts)
	if len(a.byName) > 0 {
		brief = AliasNote + "\n\n" + brief
	}
	return brief, a
}

// brief is Brief with names hidden behind a.
func (r *Report) brief(a *Aliases, n int, domainHosts []*regexp.Regexp) string {
	var texts []string
	for _, g := range r.Groups {
		texts = append(texts, g.Sample.Message)
		texts = append(texts, g.Sample.raw)
		texts = append(texts, g.Sample.Context...)
		texts = append(texts, g.Files...)
	}
	a.learn(texts, append(append([]*regexp.Regexp{}, hostPatterns...), domainHosts...))

	hideAll := func(in []string) []string {
		out := make([]string, len(in))
		for i, s := range in {
			out[i] = a.hide(s)
		}
		return out
	}
	masked := *r
	masked.Groups = make([]Group, len(r.Groups))
	for i, g := range r.Groups {
		if n <= 0 || i < n {
			g.Sample.Message = a.hide(g.Sample.Message)
			g.Sample.Context = hideAll(g.Sample.Context)
			g.Files = hideAll(g.Files)
		}
		masked.Groups[i] = g
	}
	return masked.Brief(n)
}
