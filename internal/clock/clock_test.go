package clock

import (
	"testing"
	"time"
)

func TestRealAfterFunc(t *testing.T) {
	c := Real()
	fired := make(chan struct{})
	c.AfterFunc(time.Millisecond, func() { close(fired) })
	select {
	case <-fired:
	case <-time.After(time.Second):
		t.Fatal("AfterFunc callback did not fire")
	}
}

func TestRealStop(t *testing.T) {
	c := Real()
	fired := make(chan struct{})
	tm := c.AfterFunc(time.Hour, func() { close(fired) })
	if !tm.Stop() {
		t.Fatal("Stop on pending timer returned false")
	}
	if tm.Stop() {
		t.Fatal("second Stop returned true")
	}
}
