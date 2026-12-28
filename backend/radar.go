package main

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
)

// RSSHub publishes its radar rules at /api/radar/rules: domain → subdomain ("." for none) → rules, plus a "_name".
type radarRule struct {
	Title  string `json:"title"`
	Source any    `json:"source"` // a path pattern or a list of them
	Target any    `json:"target"`
}

type Candidate struct {
	Site  string `json:"site"`
	Title string `json:"title"`
	Route string `json:"route"`
}

var (
	paramRe          = regexp.MustCompile(`:(\w+)`)
	optionalSuffixRe = regexp.MustCompile(`:\w+$`)
	targetRe         = regexp.MustCompile(`/([^/:]*):(\w+)(\?|\{[^}]*\})?`)
)

func literal(s string) string { return strings.ReplaceAll(regexp.QuoteMeta(s), `\*`, `.*`) }

// A path parameter may end in "?" (optional), while a separate "?" starts
// the actual URL query. Keep the optional marker before the end of the
// pattern, a slash, or an additional query delimiter.
func splitRadarQuery(src string) (string, string) {
	for i, c := range src {
		if c != '?' {
			continue
		}
		if (i+1 == len(src) || src[i+1] == '/' || src[i+1] == '?') && optionalSuffixRe.MatchString(src[:i]) {
			continue
		}
		return src[:i], src[i+1:]
	}
	return src, ""
}

// radarMatch fits a radar source pattern ("/:user/:repo?", "/s/:name", "/*", "/watch?v=:id") to a link's path and query;
// it returns the captured params, or nil when the link does not fit.
func radarMatch(src, path string, query url.Values) map[string]string {
	src, q := splitRadarQuery(src)
	if s, err := url.PathUnescape(src); err == nil {
		src = s
	}
	var re strings.Builder
	var names []string
	re.WriteString("(?i)^")
	for _, seg := range strings.Split(strings.Trim(src, "/"), "/") {
		switch {
		case seg == "":
		case seg == "*":
			re.WriteString(`(?:/.*)?`)
		case strings.HasPrefix(seg, ":") && paramRe.FindString(seg) == seg[:len(seg)-1] && (seg[len(seg)-1] == '?' || seg[len(seg)-1] == '*'):
			names = append(names, seg[1:len(seg)-1])
			if seg[len(seg)-1] == '?' {
				re.WriteString(`(?:/([^/]+))?`)
			} else {
				re.WriteString(`(?:/(.+))?`)
			}
		default:
			re.WriteString("/")
			last := 0
			for _, m := range paramRe.FindAllStringSubmatchIndex(seg, -1) {
				re.WriteString(literal(seg[last:m[0]]) + `([^/]+)`)
				names = append(names, seg[m[2]:m[3]])
				last = m[1]
			}
			re.WriteString(literal(seg[last:]))
		}
	}
	re.WriteString(`/?$`)
	rx, err := regexp.Compile(re.String())
	if err != nil {
		return nil
	}
	m := rx.FindStringSubmatch(path)
	if m == nil {
		return nil
	}
	p := map[string]string{}
	for i, n := range names {
		p[n] = m[i+1]
	}
	for pair := range strings.SplitSeq(q, "&") {
		if pair == "" {
			continue
		}
		k, v, _ := strings.Cut(pair, "=")
		got := query.Get(k)
		switch {
		case got == "":
			return nil
		case strings.HasPrefix(v, ":"):
			p[v[1:]] = got
		case v != "*" && v != got:
			return nil
		}
	}
	return p
}

// fillTarget puts params into a target route; a missing optional param drops its segment, a missing required one fails.
func fillTarget(t string, p map[string]string) (string, bool) {
	ok := t != ""
	out := targetRe.ReplaceAllStringFunc(t, func(m string) string {
		sm := targetRe.FindStringSubmatch(m)
		v := p[sm[2]]
		switch {
		case v != "" && strings.HasPrefix(sm[3], "{"):
			return "/" + sm[1] + v // a {regex} param may span several segments
		case v != "":
			return "/" + sm[1] + url.PathEscape(v)
		case sm[3] == "?":
			return ""
		}
		ok = false
		return m
	})
	return out, ok
}

func sources(s any) (out []string) {
	switch v := s.(type) {
	case string:
		out = []string{v}
	case []any:
		for _, x := range v {
			if str, ok := x.(string); ok {
				out = append(out, str)
			}
		}
	}
	return
}

// resolve lists the RSSHub routes that fit a web page link, the way the RSSHub Radar extension does.
func resolve(rules map[string]map[string]json.RawMessage, link string) []Candidate {
	link = strings.TrimSpace(link)
	if !strings.Contains(link, "://") {
		link = "https://" + link
	}
	u, err := url.Parse(link)
	if err != nil || u.Hostname() == "" {
		return []Candidate{}
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	path := u.Path
	// shortcut: radar only knows t.me/s/<channel>, so plain channel links get the /s prefix; add aliases here as sites need them
	if host == "t.me" && !strings.HasPrefix(path, "/s/") {
		path = "/s" + path
	}
	labels := strings.Split(host, ".")
	for i := range len(labels) - 1 {
		site, ok := rules[strings.Join(labels[i:], ".")]
		if !ok {
			continue
		}
		sub := strings.Join(labels[:i], ".")
		if sub == "" {
			sub = "."
		}
		var name string
		json.Unmarshal(site["_name"], &name)
		out := []Candidate{}
		seen := map[string]bool{}
		// links often drop "www." or add "m.", so the bare and www rules are tried too
		for _, key := range []string{sub, ".", "www"} {
			var rs []radarRule
			if json.Unmarshal(site[key], &rs) != nil {
				continue
			}
			for _, r := range rs {
				target, _ := r.Target.(string)
				for _, src := range sources(r.Source) {
					p := radarMatch(src, path, u.Query())
					if p == nil {
						continue
					}
					if route, ok := fillTarget(target, p); ok {
						if !seen[route] {
							seen[route] = true
							out = append(out, Candidate{name, r.Title, route})
						}
						break
					}
				}
			}
		}
		return out
	}
	return []Candidate{}
}
