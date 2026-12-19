package events

import (
	"encoding/json"
	"sort"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const DefaultCoalesceWindow = 100 * time.Millisecond

type Message struct {
	Seq      int64
	At       time.Time
	Entity   write.Entity
	EntityID int64
	Change   json.RawMessage
}

type entityKey struct {
	entity write.Entity
	id     int64
}

type pendingMessage struct {
	msg    Message
	fields map[string]json.RawMessage
}

func Coalesce(events []Event) []Message {
	if len(events) == 0 {
		return nil
	}
	sorted := append([]Event(nil), events...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Seq < sorted[j].Seq })
	byEntity := map[entityKey]*pendingMessage{}
	var order []*pendingMessage
	for _, e := range sorted {
		key := entityKey{entity: e.Entity, id: e.EntityID}
		p, ok := byEntity[key]
		if !ok {
			p = &pendingMessage{msg: Message{Entity: e.Entity, EntityID: e.EntityID}}
			byEntity[key] = p
			order = append(order, p)
		}
		p.merge(e)
	}
	out := make([]Message, 0, len(order))
	for _, p := range order {
		out = append(out, p.message())
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out
}

func (p *pendingMessage) merge(e Event) {
	p.msg.Seq = e.Seq
	p.msg.At = e.At
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(e.Change, &fields); err != nil || fields == nil {
		p.fields = nil
		p.msg.Change = append(json.RawMessage(nil), e.Change...)
		return
	}
	if p.fields == nil {
		p.fields = map[string]json.RawMessage{}
	}
	for k, v := range fields {
		p.fields[k] = v
	}
	p.msg.Change = nil
}

func (p *pendingMessage) message() Message {
	msg := p.msg
	if p.fields != nil {
		change, err := json.Marshal(p.fields)
		if err == nil {
			msg.Change = change
		}
	}
	if len(msg.Change) == 0 {
		msg.Change = json.RawMessage("{}")
	}
	return msg
}
