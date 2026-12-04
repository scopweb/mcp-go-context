package continuity

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/scopweb/mcp-go-context/internal/config"
	"github.com/scopweb/mcp-go-context/internal/memory"
)

func TestHandoffRoundTripAndConflict(t *testing.T) {
	root := t.TempDir()
	if _, err := exec.LookPath("git"); err == nil {
		cmd := exec.Command("git", "init")
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init: %v\n%s", err, out)
		}
		branch := exec.Command("git", "checkout", "-b", "feature")
		branch.Dir = root
		_ = branch.Run()
	}
	storage := filepath.Join(t.TempDir(), "memory")
	mem, err := memory.New(config.MemoryConfig{Enabled: true, StoragePath: storage, MaxEntries: 20, SessionTTLDays: 30}, "other")
	if err != nil {
		t.Fatal(err)
	}
	svc := New(storage, mem)
	first, err := svc.Save(Input{Path: root, SourceClient: "claude", Objective: "share memory", NextStep: "open OpenCode"})
	if err != nil {
		t.Fatal(err)
	}
	if first.Revision != 1 {
		t.Fatalf("revision = %d", first.Revision)
	}
	second, err := svc.Save(Input{
		Path: root, HandoffID: first.HandoffID, ExpectedRevision: 1,
		SourceClient: "opencode", Objective: "share memory", NextStep: "run tests",
	})
	if err != nil {
		t.Fatal(err)
	}
	if second.Revision != 2 {
		t.Fatalf("revision = %d", second.Revision)
	}
	_, err = svc.Save(Input{
		Path: root, HandoffID: first.HandoffID, ExpectedRevision: 1,
		SourceClient: "claude", Objective: "stale", NextStep: "do not overwrite",
	})
	conflict, ok := IsConflict(err)
	if !ok {
		t.Fatalf("expected conflict, got %v", err)
	}
	if conflict.Current.Revision != 2 || conflict.SavedAs == "" {
		t.Fatalf("conflict = %+v", conflict)
	}
	view, err := svc.Resume(root, "", "", "", "full", 1000)
	if err != nil {
		t.Fatal(err)
	}
	if view.Handoff == nil || view.Handoff.HandoffID != first.HandoffID || view.Handoff.NextStep != "run tests" {
		t.Fatalf("automatic resume selected %#v", view.Handoff)
	}
	text := FormatResume(view, 1000)
	if !strings.Contains(text, "run tests") || !strings.Contains(text, first.ProjectID) {
		t.Fatalf("formatted resume missing state:\n%s", text)
	}
}

func TestResumeDoesNotSelectAnotherBranch(t *testing.T) {
	root := t.TempDir()
	storage := filepath.Join(t.TempDir(), "memory")
	svc := New(storage, nil)
	saved, err := svc.Save(Input{Path: root, HandoffID: "other-work", Objective: "different task", NextStep: "wait"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("git"); err != nil {
		view, err := svc.Resume(root, saved.ProjectID, "", "", "", 500)
		if err != nil {
			t.Fatal(err)
		}
		if view.Handoff == nil {
			t.Fatal("without git branch information the only handoff should be selectable by id, not rejected")
		}
		return
	}
	cmd := exec.Command("git", "init")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	exec.Command("git", "-C", root, "checkout", "-b", "main").Run()
	view, err := svc.Resume(root, "", "", "", "", 500)
	if err != nil {
		t.Fatal(err)
	}
	if view.Handoff != nil && view.Handoff.Branch != "" && view.Project.Branch != "" && view.Handoff.Branch != view.Project.Branch {
		t.Fatalf("selected handoff from another branch: %+v", view.Handoff)
	}
}

// recordingMirror remembers what the service publishes and what it removes.
type recordingMirror struct {
	mirrored []string
	removed  []string
}

func (m *recordingMirror) MirrorHandoff(rec HandoffRecord) error {
	m.mirrored = append(m.mirrored, rec.HandoffID)
	return nil
}

func (m *recordingMirror) RemoveMirroredHandoff(projectID, handoffID string) error {
	m.removed = append(m.removed, handoffID)
	return nil
}

func TestDeleteHandoffRemovesItAndItsNote(t *testing.T) {
	root := t.TempDir()
	storage := filepath.Join(t.TempDir(), "memory")
	svc := New(storage, nil)
	mirror := &recordingMirror{}
	svc.SetMirror(mirror)

	saved, err := svc.Save(Input{Path: root, HandoffID: "smoke-test-1", Objective: "probar", NextStep: "borrar"})
	if err != nil {
		t.Fatal(err)
	}
	if len(mirror.mirrored) != 1 {
		t.Fatalf("mirrored = %v", mirror.mirrored)
	}

	deleted, err := svc.Delete(root, saved.ProjectID, "smoke-test-1")
	if err != nil {
		t.Fatal(err)
	}
	if !deleted {
		t.Fatal("the handoff should have been deleted")
	}
	if len(mirror.removed) != 1 || mirror.removed[0] != "smoke-test-1" {
		t.Fatalf("removed = %v", mirror.removed)
	}
	if _, err := os.Stat(path(storage, saved.ProjectID, "smoke-test-1")); !os.IsNotExist(err) {
		t.Fatalf("the file of the handoff should be gone, got %v", err)
	}

	// A handoff that does not exist is reported, not an error.
	deleted, err = svc.Delete(root, saved.ProjectID, "smoke-test-1")
	if err != nil {
		t.Fatal(err)
	}
	if deleted {
		t.Fatal("the handoff should not exist anymore")
	}

	// The identifier is normalized, so another spelling finds the same slot.
	if _, err := svc.Save(Input{Path: root, HandoffID: "smoke-test-2", Objective: "probar", NextStep: "borrar"}); err != nil {
		t.Fatal(err)
	}
	deleted, err = svc.Delete(root, saved.ProjectID, "Smoke Test 2")
	if err != nil {
		t.Fatal(err)
	}
	if !deleted {
		t.Fatal("the normalized identifier should have been found")
	}
}
