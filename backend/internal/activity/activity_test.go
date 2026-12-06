package activity

import (
	"strings"
	"testing"

	"github.com/kyleaupton/arrflix/internal/configmanifest"
	"github.com/kyleaupton/arrflix/internal/model"
)

func TestRegistered(t *testing.T) {
	t.Parallel()
	if err := CheckRegistry(Registered); err != nil {
		t.Fatal(err)
	}
}

type fakeEvent struct {
	kind      string
	retention Retention
	subjects  []model.ActivitySubject
}

func (e fakeEvent) Kind() string                      { return e.kind }
func (e fakeEvent) Retention() Retention              { return e.retention }
func (e fakeEvent) Summary() string                   { return "" }
func (e fakeEvent) Subjects() []model.ActivitySubject { return e.subjects }
func (e fakeEvent) Data() any                         { return nil }
func (e fakeEvent) Evidence() *model.EvidenceRef      { return nil }

func TestCheckRegistry(t *testing.T) {
	t.Parallel()

	ok := func(kind string) fakeEvent {
		return fakeEvent{kind: kind, retention: RetentionForever,
			subjects: []model.ActivitySubject{Primary(SubjectUser, "u1")}}
	}
	cases := []struct {
		name   string
		events []Event
		want   string
	}{
		{"valid", []Event{ok("a.created"), ok("a.deleted")}, ""},
		{"duplicate kind", []Event{ok("a.created"), ok("a.created")}, "registered twice"},
		{"empty kind", []Event{ok("")}, "empty kind"},
		{"no retention", []Event{fakeEvent{kind: "a.x",
			subjects: []model.ActivitySubject{Primary(SubjectUser, "u1")}}}, "no retention"},
		{"no primary", []Event{fakeEvent{kind: "a.x", retention: RetentionRoutine,
			subjects: []model.ActivitySubject{Related(SubjectUser, "u1")}}}, "exactly one primary"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := CheckRegistry(tc.events)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestCheckSubjects(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		subjects []model.ActivitySubject
		want     string
	}{
		{"one primary", []model.ActivitySubject{Primary(SubjectLibrary, "l1")}, ""},
		{"primary and related", []model.ActivitySubject{
			Primary(SubjectRoutingRule, "r1"), Related(SubjectLibrary, "l1")}, ""},
		{"none", nil, "exactly one primary"},
		{"two primaries", []model.ActivitySubject{
			Primary(SubjectLibrary, "l1"), Primary(SubjectLibrary, "l2")}, "exactly one primary"},
		{"repeat", []model.ActivitySubject{
			Primary(SubjectLibrary, "l1"), Related(SubjectLibrary, "l1")}, "appears twice"},
		{"empty id", []model.ActivitySubject{Primary(SubjectLibrary, "")}, "needs a type and an id"},
		{"bad role", []model.ActivitySubject{{Type: SubjectLibrary, ID: "l1", Role: "other"}}, "unknown role"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := CheckSubjects(tc.subjects)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestConfigSubjectsMatchManifest(t *testing.T) {
	t.Parallel()
	subjects := map[string]bool{}
	for _, s := range ConfigSubjects {
		subjects[string(s)] = true
	}
	kinds := map[string]bool{}
	for _, e := range configmanifest.Entities {
		kinds[string(e.Kind)] = true
		if !subjects[string(e.Kind)] {
			t.Errorf("configmanifest kind %q has no subject type in ConfigSubjects", e.Kind)
		}
	}
	for s := range subjects {
		if !kinds[s] {
			t.Errorf("config subject type %q is not a configmanifest kind", s)
		}
	}
}

func TestSessionKindsAreAuthentication(t *testing.T) {
	t.Parallel()
	for _, ev := range Registered {
		if strings.HasPrefix(ev.Kind(), "session.") && ev.Retention() != RetentionAuthentication {
			t.Errorf("%s retention = %s, want authentication", ev.Kind(), ev.Retention())
		}
	}
}
