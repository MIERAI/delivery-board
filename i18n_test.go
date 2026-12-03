package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// usedMessages: every text the board translates — tr("…") in the Go sources, {{t "…"}} / (t "…") in the templates,
// and the status words.
func usedMessages(t *testing.T) []string {
	t.Helper()
	var out []string
	add := func(files []string, re *regexp.Regexp) {
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range re.FindAllStringSubmatch(string(src), -1) {
				out = append(out, m[1])
			}
		}
	}
	gos, _ := filepath.Glob("*.go")
	add(gos, regexp.MustCompile(`\btr\("([^"]+)"\)`))
	tpls, _ := filepath.Glob("web/*.html")
	add(tpls, regexp.MustCompile(`(?:\{\{|\()t "([^"]+)"`))
	for _, w := range words {
		out = append(out, w)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

var verbRe = regexp.MustCompile(`%[-+# 0]*[0-9]*(?:\.[0-9]+)?[a-zA-Z%]`)

func TestCatalogs(t *testing.T) {
	used := usedMessages(t)
	if len(used) < 50 {
		t.Fatalf("found only %d messages: the scan is broken", len(used))
	}
	for lang, cat := range languages {
		if cat == nil {
			continue
		}
		for _, k := range used {
			v, ok := cat[k]
			if !ok {
				t.Errorf("%s: no translation for %q", lang, k)
				continue
			}
			if a, b := verbRe.FindAllString(k, -1), verbRe.FindAllString(v, -1); !slices.Equal(a, b) {
				t.Errorf("%s: %q → %q: verbs %v ≠ %v", lang, k, v, a, b)
			}
		}
		for k := range cat {
			if !slices.Contains(used, k) {
				t.Errorf("%s: %q is translated but not used", lang, k)
			}
		}
	}
}

func TestLanguageConfig(t *testing.T) {
	cfg, err := ParseConfig([]byte(testConfig))
	if err != nil || cfg.Language != "zh" {
		t.Fatalf("default language %q, %v", cfg.Language, err)
	}
	if _, err := ParseConfig([]byte("language: fr\n" + testConfig)); err == nil || !strings.Contains(err.Error(), "ja, zh") {
		t.Errorf("unknown language: %v", err)
	}
}

func TestPagesInJapanese(t *testing.T) {
	cfg, err := ParseConfig([]byte("language: ja\n" + testConfig))
	if err != nil {
		t.Fatal(err)
	}
	setLanguage(cfg.Language)
	t.Cleanup(func() { setLanguage("") })
	b := &Board{cfg: cfg, now: func() time.Time { return t0 }, states: map[string]*PipelineState{}, promoted: map[string]time.Time{},
		live: map[string]liveResult{}}
	b.states["app"] = collectTest(t, newWorld(time.Hour))
	if n := runByID(t, b.states["app"], "pr-1").Steps[0].Note; n != "2 回" {
		t.Errorf("review note %q", n)
	}
	h := b.Handler()
	for path, want := range map[string][]string{
		"/":             {`<html lang="ja">`, "環境 2/2 正常", "デリバリー履歴", "1 件遅れ · promote 可能"},
		"/?p=app":       {"GitHub で Promote"},
		"/run/app/pr-1": {"所要時間", "prod 反映", "dev 反映"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		body := rec.Body.String()
		for _, w := range want {
			if rec.Code != 200 || !strings.Contains(body, w) {
				t.Errorf("GET %s: %d, missing %q", path, rec.Code, w)
			}
		}
		for _, zh := range []string{"交付历史", "耗时", "上线", "健康"} {
			if strings.Contains(body, zh) {
				t.Errorf("GET %s: zh text %q left", path, zh)
			}
		}
	}
}
