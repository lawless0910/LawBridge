// Package update finds out whether a newer LawOps release is on GitHub and
// downloads its installer, checked against the release's SHA256SUMS.
//
// It only talks to GitHub: the releases API for the latest release, and the
// release's own download links (which GitHub redirects to its file host).
// Nothing about the user or the machine is sent.
package update

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Repo is the GitHub repository releases come from.
const Repo = "lawless0910/LawOps"

// API is GitHub's API root; tests point it elsewhere.
var API = "https://api.github.com"

// DownloadPrefix is where every file of a release must come from.
var DownloadPrefix = "https://github.com/" + Repo + "/releases/download/"

// SumsName is the checksum file published with every release.
const SumsName = "SHA256SUMS"

// maxSetup bounds a download, so a bad release cannot fill the disk.
const maxSetup = 300 << 20

const userAgent = "LawOps-updater"

// Asset is one file of a release.
type Asset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	Size int64  `json:"size"`
}

// Release is the latest published release.
type Release struct {
	Version string `json:"version"` // "0.2.0", without the tag's "v"
	Notes   string `json:"notes"`   // the release text, as written
	Page    string `json:"page"`    // the release's web page
	Setup   Asset  `json:"setup"`   // the installer; empty Name if missing
	sums    Asset
}

// Parse reads the leading "1.2.3" of a version such as "v1.2.3",
// "1.2.3" or "v1.2.3-4-gabcdef-dirty" (a build after the tag 1.2.3). It
// reports false for anything else, such as a bare commit hash.
func Parse(v string) ([3]int, bool) {
	var n [3]int
	v = strings.TrimPrefix(v, "v")
	for i := 0; i < 3; i++ {
		j := 0
		for j < len(v) && v[j] >= '0' && v[j] <= '9' {
			j++
		}
		if j == 0 || j > 6 {
			return n, false
		}
		n[i], _ = strconv.Atoi(v[:j])
		v = v[j:]
		if i < 2 {
			if !strings.HasPrefix(v, ".") {
				return n, false
			}
			v = v[1:]
		}
	}
	if v != "" && v[0] != '-' && v[0] != '+' {
		return n, false
	}
	return n, true
}

// Newer reports whether latest is a higher version than current. A current
// version that is not a release (a development build) is never behind.
func Newer(latest, current string) bool {
	l, ok1 := Parse(latest)
	c, ok2 := Parse(current)
	if !ok1 || !ok2 {
		return false
	}
	for i := range l {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

// Client checks and downloads.
type Client struct {
	HTTP *http.Client
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Minute}
}

func (c *Client) get(ctx context.Context, url, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return resp, nil
}

// Latest returns the latest published release (drafts and pre-releases are
// not "latest" on GitHub).
func (c *Client) Latest(ctx context.Context) (*Release, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	resp, err := c.get(ctx, API+"/repos/"+Repo+"/releases/latest", "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var doc struct {
		Tag    string  `json:"tag_name"`
		Body   string  `json:"body"`
		Page   string  `json:"html_url"`
		Assets []Asset `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&doc); err != nil {
		return nil, fmt.Errorf("reading the latest release: %w", err)
	}
	if _, ok := Parse(doc.Tag); !ok {
		return nil, fmt.Errorf("the latest release has an unexpected tag %q", doc.Tag)
	}
	r := &Release{Version: strings.TrimPrefix(doc.Tag, "v"), Notes: doc.Body, Page: doc.Page}
	for _, a := range doc.Assets {
		switch {
		case a.Name == SumsName:
			r.sums = a
		case strings.HasPrefix(a.Name, "LawOps-Setup-") && strings.HasSuffix(a.Name, ".exe"):
			r.Setup = a
		}
	}
	if r.Page == "" || !strings.HasPrefix(r.Page, "https://github.com/"+Repo+"/") {
		r.Page = "https://github.com/" + Repo + "/releases/latest"
	}
	return r, nil
}

// checkURL refuses links that do not point at this repository's releases.
func checkURL(a Asset) error {
	if !strings.HasPrefix(a.URL, DownloadPrefix) || path.Base(a.URL) != a.Name {
		return fmt.Errorf("unexpected download link for %s", a.Name)
	}
	return nil
}

// sumFor finds name's checksum in a SHA256SUMS file ("<hex>  <path>").
func sumFor(sums io.Reader, name string) (string, error) {
	sc := bufio.NewScanner(sums)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && path.Base(strings.TrimPrefix(f[1], "*")) == name && len(f[0]) == 64 {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("%s has no checksum for %s", SumsName, name)
}

// Progress gets the bytes downloaded so far and the total (0 if unknown).
type Progress func(done, total int64)

// Download saves the release's installer in dir and checks it against the
// release's SHA256SUMS. It returns the installer's path; on any error
// nothing is left behind.
func (c *Client) Download(ctx context.Context, r *Release, dir string, progress Progress) (string, error) {
	if r.Setup.Name == "" {
		return "", errors.New("this release has no installer")
	}
	if r.sums.Name == "" {
		return "", fmt.Errorf("this release has no %s", SumsName)
	}
	for _, a := range []Asset{r.Setup, r.sums} {
		if err := checkURL(a); err != nil {
			return "", err
		}
	}
	resp, err := c.get(ctx, r.sums.URL, "")
	if err != nil {
		return "", err
	}
	want, err := sumFor(io.LimitReader(resp.Body, 1<<20), r.Setup.Name)
	resp.Body.Close()
	if err != nil {
		return "", err
	}

	resp, err = c.get(ctx, r.Setup.URL, "")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	out := filepath.Join(dir, r.Setup.Name)
	f, err := os.Create(out)
	if err != nil {
		return "", err
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(out)
		}
	}()
	total := resp.ContentLength
	if total <= 0 {
		total = r.Setup.Size
	}
	h := sha256.New()
	var done int64
	buf := make([]byte, 256<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			done += int64(n)
			if done > maxSetup {
				return "", errors.New("the installer is larger than expected")
			}
			h.Write(buf[:n])
			if _, err := f.Write(buf[:n]); err != nil {
				return "", err
			}
			if progress != nil {
				progress(done, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", rerr
		}
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return "", fmt.Errorf("the downloaded installer is damaged (SHA256 %s, expected %s)", got, want)
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	ok = true
	return out, nil
}
