package tui

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFilePickerLiveFilterAndEscape(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"alpha.txt", "BETA.txt", ".hidden"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	fp := filePickerModel{path: dir, height: 12}.loadDir()
	fp, _, _ = fp.update(key("/"))
	fp, _, _ = fp.update(key("beta"))
	if len(fp.items) != 1 || fp.items[0].name != "BETA.txt" {
		t.Fatalf("filter did not narrow: %v", fp.items)
	}
	fp, _, _ = fp.update(key("esc"))
	if len(fp.items) != 2 || fp.filterActive {
		t.Fatal("escape did not restore directory")
	}
	fp, _, _ = fp.update(key("."))
	if len(fp.items) != 3 {
		t.Fatal("hidden-file toggle failed")
	}
}
func TestFilePickerFailedLoadClearsSelectableItems(t *testing.T) {
	fp := filePickerModel{path: filepath.Join(t.TempDir(), "missing"), items: []localFileItem{{name: "stale"}}}.loadDir()
	if fp.err == nil || len(fp.items) != 0 {
		t.Fatal("failed load retained stale entries")
	}
	_, _, selected := fp.update(key("enter"))
	if selected != "" {
		t.Fatal("selected stale item")
	}
}
func TestFilePickerPathEntry(t *testing.T) {
	dir := t.TempDir()
	fp := newFilePicker()
	fp, _, _ = fp.update(key("p"))
	fp.pathInput.SetValue(dir)
	fp, _, _ = fp.update(key("enter"))
	if fp.path != dir || fp.pathActive {
		t.Fatalf("path input did not navigate: %s", fp.path)
	}
}

func TestFilePickerFollowsSymlinks(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "real"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "real", "inside.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{"linkdir": "real", "linkfile": "file.txt", "broken": "missing"} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	fp := filePickerModel{path: dir, height: 20}.loadDir()
	find := func(name string) int {
		for i, item := range fp.items {
			if item.name == name {
				return i
			}
		}
		t.Fatalf("%s not listed: %v", name, fp.items)
		return -1
	}
	if item := fp.items[find("linkdir")]; !item.isDir {
		t.Fatal("link to a folder is not a folder")
	}
	if item := fp.items[find("linkfile")]; item.isDir || item.broken || item.size != 4 {
		t.Fatalf("link to a file: %+v", item)
	}
	if item := fp.items[find("broken")]; !item.broken || item.isDir {
		t.Fatalf("broken link: %+v", item)
	}

	fp.cursor = find("broken")
	if _, _, selected := fp.update(key("enter")); selected != "" {
		t.Fatalf("selected a broken link: %s", selected)
	}
	fp.cursor = find("linkfile")
	if _, _, selected := fp.update(key("enter")); selected != filepath.Join(dir, "linkfile") {
		t.Fatalf("selected %q", selected)
	}
	fp.cursor = find("linkdir")
	opened, _, selected := fp.update(key("enter"))
	if selected != "" || opened.path != filepath.Join(dir, "linkdir") || len(opened.items) != 1 || opened.items[0].name != "inside.txt" {
		t.Fatalf("did not open linked folder: selected=%q path=%q items=%v", selected, opened.path, opened.items)
	}
}
