package activity

import (
	"encoding/json"
	"testing"

	"github.com/kyleaupton/arrflix/internal/model"
)

func TestConfigChange_Kind(t *testing.T) {
	t.Parallel()
	snap := map[string]any{"name": "qbit"}
	cases := []struct {
		before, after map[string]any
		kind, summary string
	}{
		{nil, snap, "downloader.created", `Downloader "qbit" created`},
		{snap, snap, "downloader.updated", `Downloader "qbit" updated`},
		{snap, nil, "downloader.deleted", `Downloader "qbit" deleted`},
	}
	for _, tc := range cases {
		c := ConfigChange{Subject: SubjectDownloader, ID: "d1", Name: "qbit", Before: tc.before, After: tc.after}
		if got := c.Kind(); got != tc.kind {
			t.Errorf("kind = %q, want %q", got, tc.kind)
		}
		if got := c.Summary(); got != tc.summary {
			t.Errorf("summary = %q, want %q", got, tc.summary)
		}
	}
	if got := (ConfigChange{Subject: SubjectEmailProvider, ID: "e1", After: snap}).Summary(); got != "Email provider created" {
		t.Errorf("unnamed summary = %q", got)
	}
}

func TestConfigChange_CauseIsRelated(t *testing.T) {
	t.Parallel()
	c := ConfigChange{
		Subject: SubjectDownloader, ID: "old", Before: map[string]any{}, After: map[string]any{},
		Cause: &ConfigCause{Kind: SubjectDownloader, ID: "new"},
	}
	subjects := c.Subjects()
	if err := CheckSubjects(subjects); err != nil {
		t.Fatal(err)
	}
	if len(subjects) != 2 || subjects[1] != Related(SubjectDownloader, "new") {
		t.Errorf("subjects = %+v, want the cause as a related subject", subjects)
	}

	c.Related = []model.ActivitySubject{Related(SubjectDownloader, "new")}
	if err := CheckSubjects(c.Subjects()); err != nil {
		t.Errorf("a cause already listed as related repeats: %v", err)
	}
}

func TestConfigChange_Data(t *testing.T) {
	t.Parallel()
	c := ConfigChange{Subject: SubjectLibrary, ID: "l1", After: map[string]any{"name": "Movies"}}
	b, err := json.Marshal(c.Data())
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"before":null,"after":{"name":"Movies"}}`; string(b) != want {
		t.Errorf("data = %s, want %s", b, want)
	}

	c.Before, c.Cause = map[string]any{}, &ConfigCause{Kind: SubjectDownloader, ID: "d2"}
	b, _ = json.Marshal(c.Data())
	if want := `{"before":{},"after":{"name":"Movies"},"cause":{"kind":"downloader","id":"d2"}}`; string(b) != want {
		t.Errorf("data = %s, want %s", b, want)
	}
}
