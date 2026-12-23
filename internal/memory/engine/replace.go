package engine

import (
	"errors"
	"reflect"
	"slices"
	"time"

	"masamong/internal/memory/search"
)

// A config change makes a new engine. It takes over from the one before while that one may still be indexing, building an
// index or storing a message, so two things must hold: nothing the old engine learns after the change is lost, and no index
// is closed that the new one uses. Under Engine.handover an engine is replaced, publishes an index or queues a room, one
// at a time; whatever the old engine is told afterwards it passes on.

// inputs are what an index is built from besides the stored messages.
type inputs struct {
	Models   Models
	Settings Settings
}

// notBuiltFrom are the fields of Models and Settings that a rebuild does not read. An engine that differs from the one
// before in these alone keeps its index as it is. A change of any other field, also of one added later, builds it again.
var notBuiltFrom = []string{"Rerank", "Summary", "Response", "Planner",
	"QueryInstruction", "SummaryPrompt", "RefTZ", "NaiveTZ", "HedgeAfter", "EmbedBatch", "Workers"}

// buildsSame says whether an index built from in would be the one built from was.
func (in inputs) buildsSame(was inputs) bool {
	same := func(a, b reflect.Value) bool {
		for i := range a.NumField() {
			if !slices.Contains(notBuiltFrom, a.Type().Field(i).Name) && !reflect.DeepEqual(a.Field(i).Interface(), b.Field(i).Interface()) {
				return false
			}
		}
		return true
	}
	return same(reflect.ValueOf(in.Models), reflect.ValueOf(was.Models)) && same(reflect.ValueOf(in.Settings), reflect.ValueOf(was.Settings))
}

// Replace puts e in the place of old, the engine of the configuration before. While the embedding space is the same, the
// loaded index goes along and keeps serving, so chat turns are not without memory until a rebuild ends. rebuild says that
// the caller should start one: the index did not go along, or was built with settings that e does not have.
func (e *Engine) Replace(old *Engine) (rebuild bool) {
	if old == nil {
		return false
	}
	// an index built without message vectors is not handed to an engine that wants them (or the reverse): its search
	// config would keep the old setting until the next rebuild
	fits := old.EmbedSpace() == e.EmbedSpace() && old.Settings.MessageVectors == e.Settings.MessageVectors && old.MessageSpace() == e.MessageSpace()
	old.handover.Lock()
	defer old.handover.Unlock()
	e.closers = old.closers
	if m := old.lastMeasure.Load(); m != nil && e.lastMeasure.Load() == nil {
		e.lastMeasure.Store(m)
	}
	old.dirtyRoom.Range(func(k, v any) bool {
		e.dirtyRoom.Store(k, v)
		return true
	})
	old.revised.Range(func(k, v any) bool {
		e.revised.Store(k, v)
		return true
	})
	ix := old.idx.Load()
	if ix != nil && old.Settings.Recipe.Version() != e.Settings.Recipe.Version() {
		for room := range ix.RoomSigs {
			e.queueRoom(room)
		}
	}
	if ix != nil && fits && ix.Recipe == e.Settings.Recipe.Version() {
		e.idx.Store(ix)
		e.builtWith = old.builtWith
		e.loadedAt.Store(old.loadedAt.Load())
		e.lastReload.Store(old.lastReload.Load())
		e.lastRead.Store(old.lastRead.Load())
		e.lastReused.Store(old.lastReused.Load())
		e.indexThere()
	}
	old.replaceBy(e)
	return ix != nil && !e.indexFits()
}

// replaceBy ends e's time in use. next is nil when nothing follows. The caller holds e.handover.
func (e *Engine) replaceBy(next *Engine) {
	e.next = next
	e.retired.Store(true)
	// the index stays attached for turns that still hold this engine; it is closed after they finish
	if ix := e.idx.Load(); ix != nil && (next == nil || next.idx.Load() != ix) {
		e.closeLater(ix)
	}
}

// indexFits says whether the loaded index was built with e's own settings.
func (e *Engine) indexFits() bool {
	e.handover.Lock()
	defer e.handover.Unlock()
	return e.idx.Load() != nil && e.builtWith != nil && inputs{e.Models, e.Settings}.buildsSame(*e.builtWith)
}

// successor is the engine that replaced e, nil while e is in use.
func (e *Engine) successor() *Engine {
	e.handover.Lock()
	defer e.handover.Unlock()
	return e.next
}

// publish puts a built index in place, unless e was replaced or is closing.
func (e *Engine) publish(ix *search.Index) bool {
	e.handover.Lock()
	defer e.handover.Unlock()
	if e.reloadStopped("publish") {
		return false
	}
	if old := e.idx.Swap(ix); old != nil {
		e.closeLater(old)
	}
	e.builtWith = &inputs{e.Models, e.Settings}
	e.loadedAt.Store(time.Now().UnixNano())
	e.indexThere()
	return true
}

// errRetired is a rebuild or a pass that ended early: the engine was replaced, or its owner is closing.
var errRetired = errors.New("memory: engine replaced by a newer configuration")
