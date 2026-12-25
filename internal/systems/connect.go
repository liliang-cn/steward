package systems

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Get reads path, which starts with a slash, from a system as JSON. There is no way
// to change a system through it.
type Get func(ctx context.Context, path string, into any) error

const (
	checkTimeout = 90 * time.Second
	maxReply     = 64 << 20
)

// UntrustedCert says that a system's certificate is not signed by an authority this
// machine knows. Nothing was sent to the system.
type UntrustedCert struct {
	Fingerprint string // SHA-256
	Subject     string
	Until       time.Time
	Changed     bool // another one was accepted before
}

func (e *UntrustedCert) Error() string {
	if e.Changed {
		return "the certificate is not the one that was accepted. If it was renewed, an admin has to accept the new one"
	}
	return "the certificate is not signed by a known authority, and nobody has accepted it"
}

func fingerprint(c *x509.Certificate) string {
	h := sha256.Sum256(c.Raw)
	return hex.EncodeToString(h[:])
}

// parseAddress checks a system's address and returns it without a final slash.
func parseAddress(v, token string) (string, error) {
	v = strings.TrimRight(strings.TrimSpace(v), "/")
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", invalid("the address must look like https://10.0.0.5:3371")
	}
	ip := net.ParseIP(u.Hostname())
	if u.Scheme == "http" && token != "" && u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return "", invalid("a token is sent over https only: use the https address")
	}
	return v, nil
}

// reader returns the Get for a system. It sends the token only to a server with a
// valid certificate, or with the one whose fingerprint is accepted.
func reader(address, token, accepted string) (Get, func()) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	if accepted != "" {
		tr.TLSClientConfig = &tls.Config{
			InsecureSkipVerify: true, // replaced by the comparison below
			VerifyConnection: func(cs tls.ConnectionState) error {
				c := cs.PeerCertificates[0]
				if got := fingerprint(c); got != accepted {
					return &UntrustedCert{Fingerprint: got, Subject: c.Subject.String(), Until: c.NotAfter, Changed: true}
				}
				return nil
			},
		}
	}
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(ctx context.Context, path string, into any) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+path, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Accept", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := client.Do(req)
		if err != nil {
			return connectError(err)
		}
		defer res.Body.Close()
		switch {
		case res.StatusCode >= 300 && res.StatusCode < 400:
			to := res.Header.Get("Location")
			if u, err := url.Parse(to); err == nil && u.Host != "" {
				to = u.Scheme + "://" + u.Host
			}
			return fmt.Errorf("the address leads on to %s: use that one", to)
		case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
			if token == "" {
				return errors.New("it wants an access token")
			}
			return errors.New("it refused the access token")
		case res.StatusCode != http.StatusOK:
			return fmt.Errorf("it answered %s to %s", res.Status, path)
		}
		b, err := io.ReadAll(io.LimitReader(res.Body, maxReply+1))
		if err != nil {
			return connectError(err)
		}
		if len(b) > maxReply {
			return fmt.Errorf("its answer to %s is larger than %d MiB", path, maxReply>>20)
		}
		if err := json.Unmarshal(b, into); err != nil {
			return fmt.Errorf("its answer to %s was not understood", path)
		}
		return nil
	}
	return get, tr.CloseIdleConnections
}

func connectError(err error) error {
	var changed *UntrustedCert
	if errors.As(err, &changed) {
		return changed
	}
	var bad *tls.CertificateVerificationError
	if errors.As(err, &bad) && len(bad.UnverifiedCertificates) > 0 {
		c := bad.UnverifiedCertificates[0]
		return &UntrustedCert{Fingerprint: fingerprint(c), Subject: c.Subject.String(), Until: c.NotAfter}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("it did not answer in time")
	}
	if u := (*url.Error)(nil); errors.As(err, &u) {
		err = u.Err // without the address, which the page shows anyway
	}
	return fmt.Errorf("it could not be reached: %w", err)
}

// Connect sets where and how a system is read, after reading it once. An empty token
// keeps the saved one, if the address stays. accept is the fingerprint of a
// certificate to accept; without it an unknown one gives an UntrustedCert.
func (s *Store) Connect(ctx context.Context, id, address, token, accept, by string) error {
	if s.o.Fetch == nil {
		return invalid("there is nothing to connect to")
	}
	s.mu.Lock()
	p := s.systems[id]
	if p == nil {
		s.mu.Unlock()
		return ErrNotFound
	}
	old := *p
	s.mu.Unlock()

	token = strings.TrimSpace(token)
	if strings.ContainsFunc(token, func(c rune) bool { return c <= ' ' || c > '~' }) {
		return invalid("the token contains a space or another character that no token has")
	}
	address, err := parseAddress(address, token)
	if err != nil {
		return err
	}
	same := address == old.Address
	if token == "" && old.Token != "" {
		if !same {
			return invalid("a new address needs its own token")
		}
		token = old.Token
	}
	if accept == "" && same {
		accept = old.Fingerprint
	}
	snap, err := s.fetch(ctx, address, token, accept)
	if err != nil {
		return err
	}
	return s.change(id, func(c *System) error {
		if !same {
			c.log(Event{At: s.now(), By: by, What: "connected it to " + address})
		} else {
			c.log(Event{At: s.now(), By: by, What: "changed how it is connected"})
		}
		if !same {
			c.Snapshot = nil // of another system, perhaps
		}
		c.Address, c.Token, c.Fingerprint = address, token, accept
		record(c, snap)
		return nil
	})
}

// Disconnect forgets the address and the token, and keeps what is known.
func (s *Store) Disconnect(id, by string) error {
	return s.change(id, func(c *System) error {
		c.Address, c.Token, c.Fingerprint = "", "", ""
		c.log(Event{At: s.now(), By: by, What: "disconnected it"})
		return nil
	})
}

func (s *Store) fetch(ctx context.Context, address, token, accepted string) (*Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	get, done := reader(address, token, accepted)
	defer done()
	snap, err := s.o.Fetch(ctx, get)
	if err != nil {
		return nil, err
	}
	snap.Taken = s.now()
	return snap, nil
}
