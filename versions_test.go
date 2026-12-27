package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// A new version begins with a new section of the changelog. Every file that names
// an image or a tag has to follow, and all of them start the same storefront.
func TestVersions(t *testing.T) {
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	mine := string(regexp.MustCompile(`(?m)^## (.+)$`).FindSubmatch(changelog)[1])
	want := map[string]string{"api": mine, "agent": mine, "": mine}
	named := regexp.MustCompile(`mushop-(api|agent|storefront)\S*?(\d+\.\d+\.\d+(?:-rc[\w.]*)?)|v(\d+\.\d+\.\d+)-mine`)
	places := 0
	err = filepath.WalkDir(".", func(path string, _ fs.DirEntry, err error) error {
		if ext := filepath.Ext(path); err != nil || path == "CHANGELOG.md" || ext != ".yaml" && ext != ".md" {
			return err
		}
		text, err := os.ReadFile(path)
		for _, m := range named.FindAllSubmatch(text, -1) {
			places++
			name, version := string(m[1]), string(m[2])+string(m[3])
			if want[name] == "" { // the first file with a storefront says which one
				want[name] = version
			}
			if version != want[name] {
				t.Errorf("%s: %s, but it should be version %s", path, m[0], want[name])
			}
		}
		return err
	})
	if err != nil || places < 10 {
		t.Error(places, "places found", err)
	}
}
