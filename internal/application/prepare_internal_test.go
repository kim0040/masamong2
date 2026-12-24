package application

import (
	"context"
	"testing"
	"time"
)

// The time in a turn's prompts is the one it was made ready with, unless that is old by then.
func TestThePreparationHandsOverItsTime(t *testing.T) {
	t.Parallel()
	p, now := NewPreparation(), time.Now()
	if _, at := p.handOver(now); !at.Equal(now) {
		t.Fatalf("nothing was made ready, and the time is %v", at)
	}
	p = NewPreparation()
	if _, _, ok := p.begin(context.Background()); !ok {
		t.Fatal("it does not begin")
	}
	for age, old := range map[time.Duration]bool{2 * time.Second: false, preparedFor: false, preparedFor + time.Second: true} {
		if _, at := p.handOver(p.at.Add(age)); at.Equal(p.at) == old {
			t.Errorf("after %v the time is %v old", age, p.at.Add(age).Sub(at))
		}
	}
	if _, _, ok := p.begin(context.Background()); ok {
		t.Fatal("it begins again after the turn did")
	}
}

// A later run ends the one before it.
func TestAPreparationHasOneRunAtATime(t *testing.T) {
	t.Parallel()
	p := NewPreparation()
	first, _, _ := p.begin(context.Background())
	second, _, _ := p.begin(context.Background())
	if first.Err() == nil || second.Err() != nil {
		t.Fatalf("the first: %v, the second: %v", first.Err(), second.Err())
	}
	p.End()
	if second.Err() == nil {
		t.Fatal("the last run goes on after the end")
	}
	(*Preparation)(nil).End()
}
