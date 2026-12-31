// Package update finds, checks and installs releases of Snapback itself.
package update

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/DevWizardHQ/snapback/internal/engine"
)

const listLimit = 2 << 20

// What follows in the text of a release is for people who have no Snapback yet. See .goreleaser.yaml.
const installMark = "<!-- install -->"

// The install tests build programs that ask a local server instead.
var (
	api  = "https://api.github.com/repos/DevWizardHQ/snapback"
	site = "https://github.com/DevWizardHQ/snapback"
)

var (
	answerTime  = 15 * time.Second
	errLimit    = errors.New("GitHub takes no more requests from this address for now; try again in an hour")
	ErrOwnBuild = errors.New("this Snapback was not installed from a release, so it cannot update itself")
)

type Release struct {
	Version   string // without "v"
	Notes     string // of every version since the installed one, newest first
	Published time.Time
}

// Name is the version and, when it is known, the day it was published.
func (r Release) Name() string {
	if r.Published.IsZero() {
		return r.Version
	}
	return r.Version + ", published " + r.Published.Format(time.DateOnly)
}

type Client struct {
	API, Site string
	HTTP      *http.Client
	OS, Arch  string
}

func New() *Client {
	return &Client{API: api, Site: site, OS: runtime.GOOS, Arch: runtime.GOARCH, HTTP: &http.Client{CheckRedirect: safeRedirect}}
}

func safeRedirect(r *http.Request, via []*http.Request) error {
	if via[0].URL.Scheme == "https" && r.URL.Scheme != "https" {
		return errors.New("the download leads to an address without https")
	}
	if len(via) > 9 {
		return errors.New("the download has too many redirects")
	}
	return nil
}

// Newer tells whether a release is newer than the installed one.
func Newer(version, installed string) bool {
	return isRelease(installed) && isRelease(version) && semver.Compare("v"+version, "v"+installed) > 0
}

func isRelease(version string) bool {
	return semver.IsValid("v"+version) && !strings.HasSuffix(version, "-dev")
}

func (c *Client) archive(version string) string {
	return fmt.Sprintf("snapback_%s_%s_%s.tar.gz", version, c.OS, c.Arch)
}

func (c *Client) get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "snapback/"+engine.Version)
	return c.HTTP.Do(req)
}

// Newest returns nil when nothing is newer. Test versions are only offered to test versions.
func (c *Client) Newest(ctx context.Context, current string) (*Release, error) {
	if !isRelease(current) {
		return nil, ErrOwnBuild
	}
	list, err := c.list(ctx)
	if errors.Is(err, errLimit) {
		return c.latest(ctx, current)
	}
	if err != nil {
		return nil, err
	}
	list = slices.DeleteFunc(list, func(r answer) bool {
		return r.Draft || !semver.IsValid(r.Tag) || semver.Compare(r.Tag, "v"+current) <= 0 ||
			semver.Prerelease(r.Tag) != "" && semver.Prerelease("v"+current) == "" ||
			!slices.ContainsFunc(r.Assets, func(a asset) bool { return a.Name == c.archive(r.Tag[1:]) })
	})
	if len(list) == 0 {
		return nil, nil
	}
	slices.SortFunc(list, func(a, b answer) int { return cmp.Or(semver.Compare(b.Tag, a.Tag), strings.Compare(a.Tag, b.Tag)) })
	var notes []string
	for _, r := range list {
		body, _, _ := strings.Cut(r.Body, installMark)
		notes = append(notes, r.Tag[1:], strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n")))
	}
	return &Release{Version: list[0].Tag[1:], Notes: strings.Join(notes, "\n\n"), Published: list[0].Published}, nil
}

// latest finds the newest release in the list of its files, which GitHub serves without a limit.
func (c *Client) latest(ctx context.Context, current string) (*Release, error) {
	limited, cancel := context.WithTimeout(ctx, answerTime)
	defer cancel()
	res, err := c.get(limited, c.Site+"/releases/latest/download/checksums.txt")
	if err != nil {
		return nil, offline(ctx, err)
	}
	defer res.Body.Close()
	if status(res) != nil {
		return nil, errLimit
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, listLimit))
	if err != nil {
		return nil, offline(ctx, err)
	}
	for _, name := range strings.Fields(string(b)) {
		version, _, _ := strings.Cut(strings.TrimPrefix(name, "snapback_"), "_")
		if name != c.archive(version) || !isRelease(version) {
			continue
		}
		if !Newer(version, current) {
			return nil, nil
		}
		return &Release{Version: version, Notes: "What is new: " + c.Site + "/releases"}, nil
	}
	return nil, errLimit
}

type answer struct {
	Tag       string    `json:"tag_name"`
	Draft     bool      `json:"draft"`
	Body      string    `json:"body"`
	Published time.Time `json:"published_at"`
	Assets    []asset   `json:"assets"`
}

type asset struct {
	Name string `json:"name"`
}

func (c *Client) list(ctx context.Context) ([]answer, error) {
	limited, cancel := context.WithTimeout(ctx, answerTime)
	defer cancel()
	res, err := c.get(limited, c.API+"/releases?per_page=30")
	if err != nil {
		return nil, offline(ctx, err)
	}
	defer res.Body.Close()
	if err := status(res); err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, listLimit))
	if err != nil {
		return nil, offline(ctx, err)
	}
	var list []answer
	if json.Unmarshal(b, &list) != nil {
		return nil, errors.New("GitHub gave an answer that Snapback cannot read; try again later")
	}
	return list, nil
}

func offline(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("GitHub cannot be reached; check the internet connection of this server: %w", err)
}

func status(res *http.Response) error {
	switch res.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusForbidden, http.StatusTooManyRequests:
		return errLimit
	}
	return fmt.Errorf("GitHub answered %d; try again later", res.StatusCode)
}
