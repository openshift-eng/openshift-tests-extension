package images

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadMirroredImages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "images.json")
	load := func(data string) error {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return LoadMirroredImages(path)
	}
	if err := LoadMirroredImages(path); err == nil {
		t.Fatal("expected an error for a missing file")
	}
	if err := load(`{"original":"mirror"}`); err != nil {
		t.Fatal(err)
	}
	if got := LocationFor("other"); got != "other" {
		t.Errorf("unexpected rewrite of unmapped image: %q", got)
	}
	for _, data := range []string{`{`, `null`, `[]`, `{"original":null}`, `{"":"mirror"}`} {
		if err := load(data); err == nil {
			t.Errorf("unexpectedly accepted %s", data)
		}
		if got := LocationFor("original"); got != "mirror" {
			t.Fatalf("invalid file changed active mapping: %q", got)
		}
	}
	if err := LoadMirroredImages(""); err != nil {
		t.Fatal(err)
	}
	if LocationFor("original") != "original" || MirroredImagesPath() != "" {
		t.Error("omitting the file should clear the previous run's mapping and path")
	}
}
