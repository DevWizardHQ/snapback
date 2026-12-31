package archive

import (
	"errors"
	"path"
	"regexp"
	"strings"
)

type Excluder struct{ rules []*regexp.Regexp }

func NewExcluder(patterns []string) (Excluder, error) {
	var e Excluder
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if len(p) > 1 {
			p = strings.TrimSuffix(p, "/")
		}
		if p == "" {
			return Excluder{}, errors.New("an exclude pattern is empty")
		}
		body := strings.NewReplacer(`\*`, `.*`, `\?`, `[^/]`).Replace(regexp.QuoteMeta(p))
		if !strings.Contains(p, "/") {
			body = `.*/` + strings.ReplaceAll(body, `.*`, `[^/]*`)
		}
		re, err := regexp.Compile(`(?s)^` + body + `(/.*)?$`)
		if err != nil {
			return Excluder{}, err
		}
		e.rules = append(e.rules, re)
	}
	return e, nil
}

func (e Excluder) Match(absPath string) bool {
	absPath = path.Clean(absPath)
	for _, re := range e.rules {
		if re.MatchString(absPath) {
			return true
		}
	}
	return false
}
