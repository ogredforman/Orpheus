package clock

import (
	"slices"
	"testing"
	"time"
)

func TestFakeAdvance(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := NewFake(start)
	var got []string
	at := func(name string) func() {
		return func() { got = append(got, name+"@"+c.Now().Sub(start).String()) }
	}

	c.AfterFunc(3*time.Second, at("c"))
	c.AfterFunc(time.Second, at("a"))
	c.AfterFunc(time.Second, at("b")) // tie with a: creation order
	stopped := c.AfterFunc(2*time.Second, at("stopped"))
	c.AfterFunc(2*time.Second, func() {
		got = append(got, "chain@2s")
		c.AfterFunc(500*time.Millisecond, at("chained")) // due within this Advance
	})
	c.AfterFunc(time.Minute, at("late"))

	if !stopped.Stop() {
		t.Fatal("Stop on pending timer returned false")
	}
	c.Advance(999 * time.Millisecond)
	if len(got) != 0 {
		t.Fatalf("fired early: %v", got)
	}
	c.Advance(9 * time.Second)

	want := []string{"a@1s", "b@1s", "chain@2s", "chained@2.5s", "c@3s"}
	if !slices.Equal(got, want) {
		t.Errorf("fired %v, want %v", got, want)
	}
	if now := c.Now(); !now.Equal(start.Add(9999 * time.Millisecond)) {
		t.Errorf("Now = %v after advancing", now)
	}
	if stopped.Stop() {
		t.Error("second Stop returned true")
	}
}

func TestFakeStopAfterFire(t *testing.T) {
	c := NewFake(time.Time{})
	tm := c.AfterFunc(0, func() {})
	c.Advance(0)
	if tm.Stop() {
		t.Error("Stop after fire returned true")
	}
}
