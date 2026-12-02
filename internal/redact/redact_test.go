package redact

import (
	"archive/zip"
	"bytes"
	"io"
	"strings"
	"testing"
)

const pw = `Pa ss"w&rd/1`

func TestBytesReplacesEveryEncoding(t *testing.T) {
	in := `typed Pa ss"w&rd/1; json "Pa ss\"w&rd/1" or "Pa ss\"w&rd/1"; form p=Pa+ss%22w%26rd%2F1; path Pa%20ss%22w&rd%2F1`
	out := string(Bytes([]byte(in), map[string]string{"BP_LOGIN_PASSWORD": pw}))
	for _, leak := range []string{pw, `Pa ss\"w&rd/1`, `Pa ss\"w&rd/1`, `Pa+ss%22w%26rd%2F1`, `Pa%20ss%22w&rd%2F1`} {
		if strings.Contains(out, leak) {
			t.Errorf("still holds %q: %s", leak, out)
		}
	}
	if strings.Count(out, "BP_LOGIN_PASSWORD") != 5 {
		t.Errorf("want 5 swaps: %s", out)
	}
}

func TestBytesNoSecretsIsUnchanged(t *testing.T) {
	if got := string(Bytes([]byte("abc"), nil)); got != "abc" {
		t.Fatal(got)
	}
	if got := string(Bytes([]byte("abc"), map[string]string{"X": ""})); got != "abc" {
		t.Fatal("an empty secret must not match everywhere:", got)
	}
}

func TestZipEntriesAreScrubbed(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{"trace.trace": `{"value":"` + `Pa ss\"w&rd/1` + `"}`, "resources/abc": "p=Pa+ss%22w%26rd%2F1", "trace.network": "ok"} {
		w, _ := zw.Create(name)
		io.WriteString(w, body)
	}
	zw.Close()
	out := copyOf(t, "trace.zip", buf.Bytes(), map[string]string{"BP_LOGIN_PASSWORD": pw})
	zr, err := zip.NewReader(bytes.NewReader(out), int64(len(out)))
	if err != nil {
		t.Fatalf("not a zip any more: %v", err)
	}
	if len(zr.File) != 3 {
		t.Fatalf("entries: %d", len(zr.File))
	}
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		if strings.Contains(string(b), "rd/1") || strings.Contains(string(b), "rd%2F1") {
			t.Errorf("%s leaks: %s", f.Name, b)
		}
	}
}

func TestBrokenZipIsScrubbedAsBytes(t *testing.T) {
	out := copyOf(t, "trace.zip", []byte("not a zip "+pw), map[string]string{"BP_LOGIN_PASSWORD": pw})
	if strings.Contains(string(out), pw) {
		t.Fatalf("leaks: %s", out)
	}
}

func TestZipThatUnpacksTooBigIsRefused(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("big")
	w.Write(bytes.Repeat([]byte("a"), 1<<20))
	zw.Close()
	defer func(m int64) { maxScrub = m }(maxScrub)
	maxScrub = 1 << 10
	b := buf.Bytes()
	if err := Copy(io.Discard, "trace.zip", bytes.NewReader(b), int64(len(b)), map[string]string{"S": pw}); err != ErrTooLarge {
		t.Fatalf("err %v, want ErrTooLarge", err)
	}
}

func TestMediaAndNoSecretsPassThrough(t *testing.T) {
	in := []byte("frame " + pw)
	if out := copyOf(t, "video.webm", in, map[string]string{"S": pw}); !bytes.Equal(out, in) {
		t.Errorf("video changed: %s", out)
	}
	if out := copyOf(t, "notes.txt", in, nil); !bytes.Equal(out, in) {
		t.Errorf("no secrets, changed: %s", out)
	}
	if out := copyOf(t, "notes.txt", in, map[string]string{"S": pw}); string(out) != "frame S" {
		t.Errorf("text: %s", out)
	}
}

func copyOf(t *testing.T, name string, b []byte, secrets map[string]string) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := Copy(&out, name, bytes.NewReader(b), int64(len(b)), secrets); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// Browsers form-encode "~" as %7E, where Go's QueryEscape leaves it bare.
func TestBytesReplacesBrowserFormEncoding(t *testing.T) {
	got := string(Bytes([]byte("user=a&pass=p%7Ew+x%21"), map[string]string{"BP_LOGIN_PASSWORD": "p~w x!"}))
	if strings.Contains(got, "p%7Ew") {
		t.Fatalf("browser form encoding survived: %s", got)
	}
}
