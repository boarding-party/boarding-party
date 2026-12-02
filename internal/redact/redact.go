// Package redact takes secrets out of what a run uploads. A persona signed in
// with an owner's login types its password through the browser, so the
// password lands in Playwright traces (in the typed value, and in the
// request that sent the form). The director swaps each secret for its name
// before it stores anything.
package redact

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"slices"
	"sort"
	"strings"
)

// Bytes replaces every secret value in b with its name: as typed, as a JSON
// string body (with and without HTML escapes) and URL-encoded (query and
// path). Secrets with empty values are skipped.
func Bytes(b []byte, secrets map[string]string) []byte {
	type swap struct{ from, to []byte }
	var swaps []swap
	seen := map[string]bool{}
	for name, v := range secrets {
		if v == "" {
			continue
		}
		for _, form := range forms(v) {
			if form != "" && !seen[form] {
				seen[form] = true
				swaps = append(swaps, swap{[]byte(form), []byte(name)})
			}
		}
	}
	// Longest first, so a longer encoding is never half-replaced by a shorter one.
	sort.Slice(swaps, func(i, j int) bool { return len(swaps[i].from) > len(swaps[j].from) })
	for _, s := range swaps {
		b = bytes.ReplaceAll(b, s.from, s.to)
	}
	return b
}

func forms(v string) []string {
	q := url.QueryEscape(v)
	// Browsers also form-encode "~", which QueryEscape leaves bare.
	out := []string{v, q, strings.ReplaceAll(q, "~", "%7E"), url.PathEscape(v)}
	for _, html := range []bool{true, false} {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(html)
		if enc.Encode(v) == nil {
			s := strings.TrimSpace(buf.String())
			out = append(out, s[1:len(s)-1])
		}
	}
	return out
}

// ErrTooLarge means a file, or a zip entry, is too big to scrub.
var ErrTooLarge = errors.New("too large to scrub for secrets")

// maxScrub caps what is scrubbed in memory: a whole text file, or one zip
// entry unpacked. A var for tests.
var maxScrub int64 = 64 << 20

// media are files a typed secret can't appear in as text: recordings and
// pictures pass through untouched.
var media = []string{".webm", ".mp4", ".png", ".jpg", ".jpeg", ".gif", ".webp"}

// Copy writes the uploaded file src (size bytes, named name) to dst with
// every secret replaced (Bytes). A zip (a Playwright trace) is rewritten
// entry by entry; a zip that won't open is scrubbed as bytes. With no
// secrets, or for media, it copies as is.
func Copy(dst io.Writer, name string, src io.ReaderAt, size int64, secrets map[string]string) error {
	whole := io.NewSectionReader(src, 0, size)
	n := strings.ToLower(name)
	if !hasAny(secrets) || slices.ContainsFunc(media, func(ext string) bool { return strings.HasSuffix(n, ext) }) {
		_, err := io.Copy(dst, whole)
		return err
	}
	if strings.HasSuffix(n, ".zip") {
		if zr, err := zip.NewReader(src, size); err == nil {
			return zipCopy(dst, zr, secrets)
		}
	}
	b, err := readCapped(whole)
	if err != nil {
		return err
	}
	_, err = dst.Write(Bytes(b, secrets))
	return err
}

func readCapped(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxScrub+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > maxScrub {
		return nil, ErrTooLarge
	}
	return b, nil
}

func hasAny(secrets map[string]string) bool {
	for _, v := range secrets {
		if v != "" {
			return true
		}
	}
	return false
}

func zipCopy(dst io.Writer, zr *zip.Reader, secrets map[string]string) error {
	zw := zip.NewWriter(dst)
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			return err
		}
		body, err := readCapped(rc)
		rc.Close()
		if err != nil {
			return err
		}
		h := f.FileHeader
		w, err := zw.CreateHeader(&zip.FileHeader{Name: h.Name, Method: h.Method, Modified: h.Modified, Comment: h.Comment})
		if err != nil {
			return err
		}
		if _, err := w.Write(Bytes(body, secrets)); err != nil {
			return err
		}
	}
	return zw.Close()
}
