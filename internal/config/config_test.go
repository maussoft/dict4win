package config

import "testing"

func TestSaveLoad(t *testing.T) {
	dir := t.TempDir()
	s, first := Load(dir)
	if !first || s.Engine != "tinyasr" || s.Language != "" {
		t.Fatalf("first run: %+v %v", s, first)
	}
	s.Language, s.LowCPU, s.NotesFolder = "nl", true, `C:\notes`
	if err := s.Save(dir); err != nil {
		t.Fatal(err)
	}
	got, first := Load(dir)
	if first || *got != *s {
		t.Fatalf("got %+v, want %+v", got, s)
	}
}
