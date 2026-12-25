package systems

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"
)

const (
	retryAfter  = time.Hour // after a failed check
	checksAtOne = 4
	maxChanges  = 40 // listed for one check
)

// ErrBusy means that a system is being checked already.
var ErrBusy = errors.New("it is being checked already")

// Check reads a system now. A system that cannot be read is no error here: that is
// in its history.
func (s *Store) Check(ctx context.Context, id string) error {
	s.mu.Lock()
	p := s.systems[id]
	switch {
	case p == nil:
		s.mu.Unlock()
		return ErrNotFound
	case p.Address == "" || s.o.Fetch == nil:
		s.mu.Unlock()
		return invalid("it is not connected")
	case s.busy[id]:
		s.mu.Unlock()
		return ErrBusy
	}
	was := *p
	s.busy[id] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.busy, id)
		s.mu.Unlock()
	}()

	snap, err := s.fetch(ctx, was.Address, was.Token, was.Fingerprint)
	if ctx.Err() != nil {
		return ctx.Err() // stopped, not failed
	}
	return s.change(id, func(c *System) error {
		if c.Address != was.Address {
			return nil // connected to another one meanwhile
		}
		if err == nil {
			record(c, snap)
			return nil
		}
		if len(c.Events) > 0 && c.Events[0].Check && c.Events[0].Error != "" {
			e := c.Events[0]
			e.At, e.Error, e.Tries = s.now(), err.Error(), e.Tries+1
			c.Events[0] = e
			return nil
		}
		c.log(Event{At: s.now(), Check: true, Error: err.Error(), Tries: 1})
		return nil
	})
}

func record(c *System, snap *Snapshot) {
	e := Event{At: snap.Taken, Check: true, Problems: len(snap.Problems)}
	if c.Snapshot != nil {
		e.Changes = diff(c.Snapshot, snap)
	}
	c.Snapshot = snap
	c.log(e)
}

// due says whether the daily check is to be made now.
func (s *Store) due(c *System, now time.Time) bool {
	if c.Address == "" {
		return false
	}
	at := time.Date(now.Year(), now.Month(), now.Day(), s.o.CheckHour, 0, 0, 0, now.Location())
	if at.After(now) {
		at = at.AddDate(0, 0, -1)
	}
	for _, e := range c.Events {
		if e.Check {
			return e.At.Before(at) || e.Error != "" && now.Sub(e.At) >= retryAfter
		}
	}
	return true
}

// Run makes the daily checks until ctx ends. A check missed while nothing ran is
// made at the start; a failed one is tried again every hour.
func (s *Store) Run(ctx context.Context) {
	if s.o.Fetch == nil {
		return
	}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		s.checkDue(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Store) checkDue(ctx context.Context) {
	var ids []string
	s.mu.Lock()
	for id, c := range s.systems {
		if s.due(c, s.now()) {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	slots := make(chan struct{}, checksAtOne)
	var wg sync.WaitGroup
	for _, id := range ids {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			if err := s.Check(ctx, id); err != nil && ctx.Err() == nil && !errors.Is(err, ErrBusy) && !errors.Is(err, ErrNotFound) {
				log.Printf("daily check: %v", err)
			}
		})
	}
	wg.Wait()
}

// diff lists what is different in b. Tables are left out: they hold what changes all
// the time, such as free space.
func diff(a, b *Snapshot) []string {
	var out []string
	add := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	facts := func(of string, a, b []Fact) {
		if of != "" {
			of += ", "
		}
		each(a, b, func(f Fact) string { return f.Name },
			func(f Fact) { add("%s%s: %s (was not there)", of, f.Name, f.Value) },
			func(f Fact) { add("%s%s: gone (was %s)", of, f.Name, f.Value) },
			func(x, y Fact) {
				if x.Value != y.Value {
					add("%s%s: %s → %s", of, x.Name, x.Value, y.Value)
				}
			})
	}
	facts("", a.Facts, b.Facts)
	each(a.Places, b.Places, func(p Place) string { return p.Name },
		func(p Place) { add("%s: new (%s)", p.Name, p.State) },
		func(p Place) { add("%s: gone", p.Name) },
		func(x, y Place) {
			if x.State != y.State {
				add("%s: %s → %s", x.Name, x.State, y.State)
			}
			facts(x.Name, x.Facts, y.Facts)
		})
	each(a.Items, b.Items, func(i Item) string { return i.Name },
		func(i Item) { add("%s: new", i.Name) },
		func(i Item) { add("%s: gone", i.Name) },
		func(x, y Item) {
			facts(x.Name, x.Facts, y.Facts)
			each(x.On, y.On, func(c Copy) string { return c.Place },
				func(c Copy) { add("%s: now also on %s (%s)", x.Name, c.Place, c.State) },
				func(c Copy) { add("%s: no longer on %s", x.Name, c.Place) },
				func(p, q Copy) {
					if p.State != q.State {
						add("%s on %s: %s → %s", x.Name, p.Place, p.State, q.State)
					}
					if !p.Active && q.Active {
						add("%s: now in use on %s", x.Name, q.Place)
					}
				})
		})
	if n := len(out); n > maxChanges {
		out = append(out[:maxChanges], fmt.Sprintf("and %d more changes", n-maxChanges))
	}
	return out
}

func each[T any](a, b []T, key func(T) string, added, gone func(T), both func(x, y T)) {
	old := make(map[string]T, len(a))
	for _, x := range a {
		old[key(x)] = x
	}
	seen := make(map[string]bool, len(b))
	for _, y := range b {
		seen[key(y)] = true
		if x, ok := old[key(y)]; ok {
			both(x, y)
		} else {
			added(y)
		}
	}
	for _, x := range a {
		if !seen[key(x)] {
			gone(x)
		}
	}
}
