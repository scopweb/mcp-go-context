package tools

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSafeVaultPathRejectsEscape(t *testing.T) {
	vault := filepath.Join(t.TempDir(), "vault")
	ok, err := safeVaultPath(vault, filepath.Join("notes", "a.md"))
	if err != nil {
		t.Fatal(err)
	}
	if escaped(vault, ok) {
		t.Fatalf("kept path %s outside %s", ok, vault)
	}

	bad := []string{"../secret.md", "..", filepath.Join("..", "secret.md")}
	if abs := filepath.Join(filepath.VolumeName(vault)+"\\", "outside.md"); filepath.IsAbs(abs) {
		bad = append(bad, abs)
	}
	for _, rel := range bad {
		if _, err := safeVaultPath(vault, rel); err == nil {
			t.Fatalf("accepted escape %q", rel)
		}
	}
}

func escaped(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return true
	}
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
