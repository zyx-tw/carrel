package carrel

import (
	"sort"
	"time"
)

// An incident note says what happened in five short parts (#1753). An admin
// writes it; the status page shows it to every member.

const incidentKind = "incidents"

// incidentParts are the note's parts in the order people read them.
var incidentParts = []struct{ key, title string }{
	{"happened", "What happened"}, {"impact", "Impact"}, {"cause", "Cause"}, {"fix", "Fix"}, {"follow_up", "Follow-up"},
}

// incidents are the notes, newest first.
func (s *Store) incidents() []D {
	out := s.SiteRows(incidentKind)
	sort.SliceStable(out, func(i, j int) bool { return str(out[i]["started_at"]) > str(out[j]["started_at"]) })
	return out
}

// incidentTime is a time of the note in UTC, so the notes sort by it.
func incidentTime(v any, name string) any {
	if str(v) == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, str(v))
	if err != nil {
		failSaying("invalid", "", "{arg} must be a time such as 2026-12-16T11:53:00+08:00", D{"arg": name}, D{"recovery": "revise_request"})
	}
	return t.UTC().Format(time.RFC3339)
}

func (e *Execution) incidentSave(a D) D {
	id := str(a["incident_id"])
	note := D{}
	if id != "" {
		if note = e.S.SiteGet(incidentKind, id); note == nil {
			fail("not_found", "No incident has this id; status_get lists them", D{"recovery": "revise_request"})
		}
	}
	for _, k := range []string{"title", "happened", "impact", "cause", "fix", "follow_up"} {
		if v, ok := a[k]; ok {
			note[k] = v
		}
	}
	for _, k := range []string{"started_at", "resolved_at"} {
		if v, ok := a[k]; ok {
			note[k] = incidentTime(v, k)
		}
	}
	for _, k := range []string{"title", "started_at", "happened", "impact"} {
		if str(note[k]) == "" {
			failSaying("invalid", "", "{arg} is required", D{"arg": k}, D{"recovery": "revise_request"})
		}
	}
	if end := str(note["resolved_at"]); end != "" && end < str(note["started_at"]) {
		fail("invalid", "resolved_at is before started_at", D{"recovery": "revise_request"})
	}
	if id == "" {
		id = str(note["started_at"])[:10] + "-" + randomID()[:6]
		note["id"] = id
	}
	note["updated_at"] = eventTime(now())
	e.S.SitePut(incidentKind, id, note)
	return D{"incident": note}
}

func (e *Execution) incidentDelete(a D) D {
	id := str(a["incident_id"])
	note := e.S.SiteGet(incidentKind, id)
	if note == nil {
		fail("not_found", "No incident has this id; status_get lists them", D{"recovery": "revise_request"})
	}
	e.S.SiteRemove(incidentKind, id)
	return D{"deleted": true, "incident": note}
}
