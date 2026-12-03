package main

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Status of a step / a run.
const (
	Done    = "done"
	Running = "running"
	Person  = "person" // waiting for a person (review answer, merge, promote)
	Failed  = "failed"
	Waiting = "waiting"
	Skip    = "skip"
	// Unknown: git has delivered the version, but the board cannot see the environment's cluster (no status source
	// answers, or the environment is declared unobserved): whether it runs there is not known. Not "running".
	Unknown = "unknown"
	// Superseded: a newer run of the pipeline, which includes this one's commit, has reached or waits at the same
	// delivery step; delivering the newer one delivers this one too. Nothing to do for this run from that step on.
	Superseded = "superseded"
)

type Step struct {
	Stage, Name, Status string
	Start, End          time.Time
	URL, Note           string
	Env                 string `json:",omitempty"` // a delivery step (promote into / deploy to this environment)
}

type Run struct {
	ID, Pipeline        string
	Name, Title         string
	Trigger, TriggerURL string
	Items               []string
	Created             time.Time
	Steps               []Step
	SHA                 string `json:"-"` // the commit of the branch it delivers ("" = not yet)
	SupersededBy        string // short sha of the newer run that includes it ("" = not superseded)
}

func (r *Run) Status() string { return overall(r.Steps) }

// Current: the first step that is not finished (the last step when all are).
func (r *Run) Current() *Step {
	for i := range r.Steps {
		if s := r.Steps[i].Status; s != Done && s != Skip {
			return &r.Steps[i]
		}
	}
	if len(r.Steps) == 0 {
		return nil
	}
	return &r.Steps[len(r.Steps)-1]
}

// Span: from the first step that started to the last that ended (open while the run is not finished).
func (r *Run) Span() (start, end time.Time) {
	start = r.Created
	for _, s := range r.Steps {
		if t := first(s.Start, s.End); !t.IsZero() {
			start = t
			break
		}
	}
	if st := r.Status(); st == Done || st == Failed || st == Unknown || st == Superseded { // nothing more will happen
		for _, s := range r.Steps {
			if t := first(s.End, s.Start); t.After(end) {
				end = t
			}
		}
	}
	return
}

func overall(steps []Step) string {
	has := map[string]bool{}
	for _, s := range steps {
		has[s.Status] = true
	}
	for _, k := range []string{Failed, Running, Person, Unknown, Superseded, Waiting} {
		if has[k] {
			return k
		}
	}
	return Done
}

// Version: one arrival of an image tag in an environment (a commit of the manifests file).
type Version struct {
	At  time.Time
	Tag string
	URL string
}

// Gate: may the version running in From be promoted into Env now?
type Gate struct {
	Env, From          string
	Candidate, Current string    // tag in From (desired by git), tag in Env
	Since              time.Time // Candidate arrived in From
	Behind             int       // releases of the pipeline between Current and Candidate (-1: unknown)
	Checks             []Check
	Ready              bool
	UpToDate           bool // Env already runs From's version: nothing to promote
	OpenPR             *ghPull
	WorkflowURL        string
	// error budget (budget.go): nil when promotions into Env are not gated
	Budget       *Budget
	Overridable  bool   // only the budget fails: a promotion stating a reason (and below zero: a fix) may pass
	OpenPRChange string // the open promotion PR's declared change kind and reason ("Change:" / "Reason:" lines)
	OpenPRReason string
	OpenPRPolicy string // why the open PR does not satisfy the budget policy ("" = it does, or not gated)
}

type Check struct {
	Name, Detail string
	OK           bool
}

type PipelineState struct {
	P     *Pipeline
	Runs  []*Run
	Envs  []*EnvState
	Gates []*Gate
	// Delivery: the deployments of each environment (DORA metrics), in the order of the environments
	Delivery []*EnvDelivery
	Updated  time.Time
	Error    string
}

func (ps *PipelineState) Env(name string) *EnvState {
	for _, e := range ps.Envs {
		if e.Name == name {
			return e
		}
	}
	return nil
}

func (ps *PipelineState) Gate(env string) *Gate {
	for _, g := range ps.Gates {
		if g.Env == env {
			return g
		}
	}
	return nil
}

type collector struct {
	gh    GitHub
	kube  Kube
	now   func() time.Time
	max   int
	p     *Pipeline
	pos   map[string]int // short sha → index in the branch's commit list (0 = newest)
	pulls []ghPull
	runs  []ghRun
	last  map[string]*ghRun // workflow name + sha → newest run
	envs  map[string]*EnvState
	hist  map[string][]Version
	full  map[string]bool // the history reaches the manifests file's first commit
	br    *branchInfo
	// budget: the error budget of an app in an environment (nil, or returning nil: not gated)
	budget func(app, env string) *Budget
}

func collectPipeline(gh GitHub, k Kube, p *Pipeline, maxRuns int, now func() time.Time, budget func(app, env string) *Budget) (*PipelineState, error) {
	c := &collector{gh: gh, kube: k, now: now, max: maxRuns, p: p, pos: map[string]int{}, last: map[string]*ghRun{},
		envs: map[string]*EnvState{}, hist: map[string][]Version{}, full: map[string]bool{}, budget: budget}
	return c.collect()
}

func (c *collector) collect() (*PipelineState, error) {
	p := c.p
	var commits []ghCommit
	if err := c.gh.Get(fmt.Sprintf("repos/%s/commits?sha=%s&per_page=100", p.Repo, url.QueryEscape(p.Branch)), false, &commits); err != nil {
		return nil, err
	}
	for i, cm := range commits {
		c.pos[short(cm.SHA)] = i
	}
	c.br = newBranchInfo(commits)
	if len(p.Changes) > 0 {
		if err := c.gh.Get(fmt.Sprintf("repos/%s/pulls?state=all&per_page=50&sort=created&direction=desc", p.Repo), false, &c.pulls); err != nil {
			return nil, err
		}
	}
	var runs struct {
		Runs []ghRun `json:"workflow_runs"`
	}
	if err := c.gh.Get(fmt.Sprintf("repos/%s/actions/runs?per_page=100", p.Repo), false, &runs); err != nil {
		return nil, err
	}
	c.runs = runs.Runs
	for i := range c.runs { // newest first: the first run of a workflow for a commit is its latest attempt
		r := &c.runs[i]
		if _, ok := c.last[r.Name+"\x00"+r.HeadSHA]; !ok {
			c.last[r.Name+"\x00"+r.HeadSHA] = r
		}
	}
	ps := &PipelineState{P: p, Updated: c.now()}
	for _, e := range p.Environments {
		st := readEnv(c.kube, e)
		c.envs[e.Name] = st
		ps.Envs = append(ps.Envs, st)
		h, err := c.history(e)
		if err != nil {
			return nil, err
		}
		c.hist[e.Name] = h
	}
	for _, e := range p.Environments {
		if e.Promotion != nil {
			g, err := c.gate(e)
			if err != nil {
				return nil, err
			}
			ps.Gates = append(ps.Gates, g)
		}
	}
	for _, e := range p.Environments {
		ps.Delivery = append(ps.Delivery, deployments(e.Name, c.hist[e.Name], c.full[e.Name], c.br))
	}
	ps.Runs = c.runs2(ps)
	return ps, nil
}

// history: the versions the environment's manifests file went through, oldest first.
func (c *collector) history(e *Environment) ([]Version, error) {
	m := e.Manifests
	var commits []ghCommit
	if err := c.gh.Get(fmt.Sprintf("repos/%s/commits?path=%s&per_page=40", m.Repo, url.QueryEscape(m.Path)), false, &commits); err != nil {
		return nil, err
	}
	c.full[e.Name] = len(commits) < 40
	var out []Version
	for _, cm := range commits {
		var f struct {
			Content string `json:"content"`
		}
		if err := c.gh.Get(fmt.Sprintf("repos/%s/contents/%s?ref=%s", m.Repo, m.Path, cm.SHA), true, &f); err != nil {
			return nil, err
		}
		raw, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(f.Content, "\n", ""))
		if err != nil {
			return nil, err
		}
		if tag := manifestTag(raw, e); tag != "" {
			out = append(out, Version{At: cm.Commit.Committer.Date, Tag: tag, URL: cm.HTMLURL})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}

// manifestTag: the environment's image tag in the content of its manifests file.
func manifestTag(raw []byte, e *Environment) string {
	m := e.Manifests
	if m.Format == "kustomize" {
		return kustomizeTag(raw, m.Image)
	}
	var doc yaml.Node
	if yaml.Unmarshal(raw, &doc) != nil || len(doc.Content) == 0 {
		return ""
	}
	if m.Key != "" {
		n := doc.Content[0]
		for _, part := range strings.Split(m.Key, ".") {
			if n = get(n, part); n == nil {
				return ""
			}
		}
		if n.Kind == yaml.ScalarNode {
			return n.Value
		}
		return ""
	}
	return helmTag(doc.Content[0], m.Image)
}

// helmTag: the tag of the first mapping {repository: image, tag: …} anywhere in the values.
func helmTag(n *yaml.Node, image string) string {
	if n.Kind == yaml.MappingNode && scalar(n, "repository") == image {
		if t := scalar(n, "tag"); t != "" {
			return t
		}
	}
	for _, c := range n.Content {
		if t := helmTag(c, image); t != "" {
			return t
		}
	}
	return ""
}

func kustomizeTag(raw []byte, image string) string {
	var k struct {
		Images []struct {
			Name   string `yaml:"name"`
			NewTag string `yaml:"newTag"`
		} `yaml:"images"`
	}
	if yaml.Unmarshal(raw, &k) != nil {
		return ""
	}
	for _, i := range k.Images {
		if i.Name == image {
			return i.NewTag
		}
	}
	return ""
}

// contains: version tag (a commit of the branch) includes commit sha.
func (c *collector) contains(sha, tag string) bool {
	a, ok1 := c.pos[short(sha)]
	b, ok2 := c.pos[short(tag)]
	return ok1 && ok2 && b <= a
}

func (c *collector) desired(env string) string {
	h := c.hist[env]
	if len(h) == 0 {
		return ""
	}
	return h[len(h)-1].Tag
}

func (c *collector) gate(e *Environment) (*Gate, error) {
	pr := e.Promotion
	from := c.envs[pr.From]
	g := &Gate{Env: e.Name, From: pr.From, Candidate: c.desired(pr.From), Current: c.desired(e.Name), Behind: -1,
		WorkflowURL: fmt.Sprintf("https://github.com/%s/actions/workflows/%s", pr.Workflow.Repo, pr.Workflow.File)}
	// arrival of the candidate in From: start of its latest unbroken stretch in the history
	h := c.hist[pr.From]
	for i := len(h) - 1; i >= 0 && h[i].Tag == g.Candidate; i-- {
		g.Since = h[i].At
	}
	g.Behind = c.behind(g.Current, g.Candidate)
	if pr.prTitle != nil {
		var open []ghPull
		if err := c.gh.Get(fmt.Sprintf("repos/%s/pulls?state=open&per_page=30", pr.Workflow.Repo), false, &open); err != nil {
			return nil, err
		}
		for i := range open {
			if pr.prTitle.MatchString(open[i].Title) {
				g.OpenPR = &open[i]
				break
			}
		}
	}
	newer := g.Candidate != "" && g.Candidate != g.Current
	g.UpToDate = g.Candidate != "" && !newer
	g.Checks = append(g.Checks, Check{Name: tr("有新版本"), OK: newer, Detail: map[bool]string{
		true: fmt.Sprintf("%s → %s", or(g.Current, "?"), g.Candidate), false: fmt.Sprintf(tr("已是 %s 的版本"), pr.From)}[newer]})
	healthy := from.Healthy() && from.Tag == g.Candidate
	detail := fmt.Sprintf(tr("%s/%s · 运行 %s"), from.Sync, from.Health, or(from.Tag, "?"))
	if !from.Observed {
		detail = tr("无法观测")
	}
	g.Checks = append(g.Checks, Check{Name: fmt.Sprintf(tr("%s 健康"), pr.From), OK: healthy, Detail: detail})
	soaked := !g.Since.IsZero() && c.now().Sub(g.Since) >= pr.Soak.Duration
	g.Checks = append(g.Checks, Check{Name: fmt.Sprintf(tr("在 %s 运行 ≥ %s"), pr.From, human(pr.Soak.Duration)), OK: soaked,
		Detail: fmt.Sprintf(tr("已运行 %s"), human(c.now().Sub(g.Since)))})
	g.Checks = append(g.Checks, Check{Name: tr("没有进行中的 promote"), OK: g.OpenPR == nil, Detail: openPRDetail(g.OpenPR)})
	g.Ready = true
	for _, ch := range g.Checks {
		g.Ready = g.Ready && ch.OK
	}
	if c.budget != nil {
		applyBudget(g, c.budget(c.p.App, e.Name))
	}
	return g, nil
}

// behind: how many versions of this pipeline lie after from up to and including to. A version = a commit with a
// release run (in a monorepo, commits of other services do not count); commits of the branch without a release.
func (c *collector) behind(from, to string) int {
	a, ok1 := c.pos[short(to)]
	b, ok2 := c.pos[short(from)]
	if !ok1 || !ok2 {
		return -1
	}
	if c.p.Release == nil {
		return b - a
	}
	seen := map[string]bool{}
	for _, r := range c.runs {
		if r.Name != c.p.Release.Name || r.HeadBranch != c.p.Branch || seen[r.HeadSHA] {
			continue
		}
		if i, ok := c.pos[short(r.HeadSHA)]; ok && i >= a && i < b {
			seen[r.HeadSHA] = true
		}
	}
	return len(seen)
}

func openPRDetail(p *ghPull) string {
	if p == nil {
		return ""
	}
	return fmt.Sprintf(tr("#%d 等合并"), p.Number)
}

// ── runs ───────────────────────────────────────────────────────────────────────────────────────────────────────────

func (c *collector) runs2(ps *PipelineState) []*Run {
	p := c.p
	var out []*Run
	used := map[string]bool{}
	n := 0
	for i := range c.pulls {
		pr := &c.pulls[i]
		ch := c.changeOf(pr)
		if ch == nil || (pr.State == "closed" && pr.MergedAt == nil) {
			continue
		}
		if n++; n > c.max {
			break
		}
		items := c.items(pr, ch)
		steps, sha := c.changeSteps(pr, ch)
		if sha != "" {
			used[sha] = true
		}
		steps = append(steps, c.delivery(sha, ps)...)
		name := pr.Title
		if len(items) > 0 {
			name = strings.Join(items[:min(2, len(items))], ", ")
			if len(items) > 2 {
				name += fmt.Sprintf(" +%d", len(items)-2)
			}
		}
		out = append(out, &Run{ID: fmt.Sprintf("pr-%d", pr.Number), Pipeline: p.ID, Name: name, Title: pr.Title,
			Trigger: fmt.Sprintf("#%d", pr.Number), TriggerURL: pr.HTMLURL, Items: items, Created: pr.CreatedAt, Steps: steps, SHA: sha})
	}
	if p.Push != nil {
		for i := range c.runs {
			r := &c.runs[i]
			if r.Name != p.Release.Name || r.Event != "push" || r.HeadBranch != p.Branch || used[r.HeadSHA] ||
				c.last[r.Name+"\x00"+r.HeadSHA] != r {
				continue
			}
			used[r.HeadSHA] = true
			out = append(out, &Run{ID: "c-" + short(r.HeadSHA), Pipeline: p.ID, Name: or(p.Push.Label, "push") + ": " + trunc(r.DisplayTitle, 70),
				Title: r.DisplayTitle, Trigger: short(r.HeadSHA), TriggerURL: fmt.Sprintf("https://github.com/%s/commit/%s", p.Repo, r.HeadSHA),
				Created: r.CreatedAt, Steps: c.delivery(r.HeadSHA, ps), SHA: r.HeadSHA})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	if len(out) > c.max {
		out = out[:c.max]
	}
	c.supersede(out)
	return out
}

// supersede marks the delivery steps a newer run makes moot. A run waiting at a delivery step (promote into an
// environment, or the deployment there) is superseded from that step on when a newer run of the pipeline — a later
// commit of the branch, so it includes this one — has reached or waits at the same step: promoting the newer one
// delivers this one too, and only the newest keeps the action. Finished steps stay as they are.
func (c *collector) supersede(runs []*Run) {
	for _, r := range runs {
		if r.SHA == "" {
			continue
		}
		for i := range r.Steps {
			s := &r.Steps[i]
			if s.Env == "" || !pendingStep(s.Status) {
				continue
			}
			n := c.newestAt(runs, r, s)
			if n == nil {
				continue
			}
			r.SupersededBy = short(n.SHA)
			for j := i; j < len(r.Steps); j++ {
				if t := &r.Steps[j]; pendingStep(t.Status) {
					t.Status, t.URL, t.Note = Superseded, "", fmt.Sprintf(tr("已包含在 %s"), short(n.SHA))
				}
			}
			break
		}
	}
}

// pendingStep: a step that is not finished (and has not failed).
func pendingStep(st string) bool {
	return st == Person || st == Waiting || st == Running || st == Unknown
}

// newestAt: the newest run (by position on the branch) that includes r's commit and has reached or waits at step s.
func (c *collector) newestAt(runs []*Run, r *Run, s *Step) *Run {
	var best *Run
	for _, n := range runs {
		if n == r || n.SHA == "" || short(n.SHA) == short(r.SHA) || !c.contains(r.SHA, n.SHA) {
			continue
		}
		for _, t := range n.Steps {
			if t.Env == s.Env && t.Name == s.Name && (t.Status == Done || t.Status == Superseded || pendingStep(t.Status) && t.Status != Waiting) {
				if best == nil || c.pos[short(n.SHA)] < c.pos[short(best.SHA)] {
					best = n
				}
			}
		}
	}
	return best
}

func (c *collector) changeOf(pr *ghPull) *Change {
	for _, ch := range c.p.Changes {
		if (ch.head != nil && ch.head.MatchString(pr.Head.Ref)) || (ch.title != nil && ch.title.MatchString(pr.Title)) {
			return ch
		}
	}
	return nil
}

func (c *collector) items(pr *ghPull, ch *Change) []string {
	if ch.items == nil {
		return nil
	}
	var files []struct {
		Filename string `json:"filename"`
	}
	if err := c.gh.Get(fmt.Sprintf("repos/%s/pulls/%d/files?per_page=100", c.p.Repo, pr.Number), pr.State == "closed", &files); err != nil {
		return nil
	}
	set := map[string]bool{}
	for _, f := range files {
		if m := ch.items.FindStringSubmatch(f.Filename); len(m) > 1 {
			set[m[1]] = true
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// changeSteps follows the change's steps; sha = the commit of the branch it yields ("" = not yet).
func (c *collector) changeSteps(pr *ghPull, ch *Change) (steps []Step, sha string) {
	open := pr.State == "open"
	for _, sd := range ch.Steps {
		switch {
		case sd.Merge:
			if pr.MergedAt == nil {
				return append(steps, Step{Stage: sd.Stage, Name: sd.Name, Status: Person, URL: pr.HTMLURL, Note: tr("等合并")}), ""
			}
			steps = append(steps, Step{Stage: sd.Stage, Name: sd.Name, Status: Done, End: *pr.MergedAt, URL: pr.HTMLURL})
			sha = pr.MergeCommitSHA
		case sd.Workflow != "" && sha == "":
			var rounds []*ghRun // newest first
			for i := range c.runs {
				if r := &c.runs[i]; r.Name == sd.Workflow && r.HeadBranch == pr.Head.Ref {
					rounds = append(rounds, r)
				}
			}
			if len(rounds) == 0 {
				steps = append(steps, Step{Stage: sd.Stage, Name: sd.Name, Status: map[bool]string{true: Waiting, false: Skip}[open]})
				continue
			}
			last := rounds[0]
			s := runStep(last, sd.Stage, sd.Name)
			s.Start = rounds[len(rounds)-1].CreatedAt
			s.Note = fmt.Sprintf(tr("%d 轮"), len(rounds))
			if s.Status == Failed && open && sd.FailureNeedsPerson {
				s.Status = Person
				if sd.PersonNote != "" {
					s.Note += " · " + sd.PersonNote
				}
			}
			steps = append(steps, s)
		case sd.Workflow != "":
			r := c.last[sd.Workflow+"\x00"+sha]
			if r == nil {
				st := Skip
				if pr.MergedAt != nil && c.now().Sub(*pr.MergedAt) < 3*time.Minute {
					st = Waiting // the run is about to start
				}
				steps = append(steps, Step{Stage: sd.Stage, Name: sd.Name, Status: st, Note: map[string]string{Skip: tr("未触发")}[st]})
				continue
			}
			steps = append(steps, c.jobSteps(r, sd.Stage, sd.Name, sd.Jobs)...)
		case sd.FollowPR != "":
			re := regexp.MustCompile(sha7(sd.FollowPR, short(sha)))
			var f *ghPull
			for i := range c.pulls {
				if re.MatchString(c.pulls[i].Head.Ref) {
					f = &c.pulls[i]
					break
				}
			}
			switch {
			case f != nil && f.MergedAt != nil:
				steps = append(steps, Step{Stage: sd.Stage, Name: sd.Name, Status: Done, End: *f.MergedAt, URL: f.HTMLURL})
				sha = f.MergeCommitSHA
			case f != nil && f.State == "open":
				return append(steps, Step{Stage: sd.Stage, Name: sd.Name, Status: Person, URL: f.HTMLURL, Note: tr("等合并")}), ""
			case f != nil:
				return append(steps, Step{Stage: sd.Stage, Name: sd.Name, Status: Failed, URL: f.HTMLURL, Note: tr("已关闭")}), ""
			case c.anyEnvContains(sha):
				steps = append(steps, Step{Stage: sd.Stage, Name: sd.Name, Status: Skip, Note: tr("没有生成 PR")})
			default:
				return append(steps, Step{Stage: sd.Stage, Name: sd.Name}), ""
			}
		}
	}
	return steps, sha
}

func (c *collector) anyEnvContains(sha string) bool {
	for _, e := range c.envs {
		if c.contains(sha, e.Tag) {
			return true
		}
	}
	return false
}

// delivery: release → (promote →) each environment, for commit sha of the branch ("" = placeholders).
func (c *collector) delivery(sha string, ps *PipelineState) []Step {
	p := c.p
	var steps []Step
	if rel := p.Release; rel != nil {
		r := c.last[rel.Name+"\x00"+sha]
		switch {
		case sha == "":
			steps = append(steps, Step{Stage: rel.Stage, Name: rel.Name})
		case r != nil:
			steps = append(steps, c.jobSteps(r, rel.Stage, rel.Name, rel.Jobs)...)
		case c.anyEnvContains(sha):
			steps = append(steps, Step{Stage: rel.Stage, Name: rel.Name, Status: Skip, Note: tr("随后续 release")})
		default:
			steps = append(steps, Step{Stage: rel.Stage, Name: rel.Name})
		}
	}
	for _, e := range p.Environments {
		var arrived *Version
		if sha != "" {
			for i, v := range c.hist[e.Name] {
				if c.contains(sha, v.Tag) {
					arrived = &c.hist[e.Name][i]
					break
				}
			}
		}
		prev := Waiting
		if len(steps) > 0 {
			prev = steps[len(steps)-1].Status
		}
		if e.Promotion != nil {
			s := Step{Stage: "Promote", Name: "promote → " + e.Name, Env: e.Name}
			g := ps.Gate(e.Name)
			switch {
			case arrived != nil:
				s.Status, s.End, s.URL = Done, arrived.At, arrived.URL
			case (prev == Done || prev == Skip) && g != nil:
				s.Status = Person
				if g.OpenPR != nil {
					s.URL, s.Note = g.OpenPR.HTMLURL, fmt.Sprintf(tr("#%d 等合并"), g.OpenPR.Number)
				} else if g.Ready {
					s.URL, s.Note = g.WorkflowURL, tr("可以 promote")
				} else if g.Overridable {
					s.URL, s.Note = g.WorkflowURL, fmt.Sprintf(tr("可以 promote(%s)"), g.Need())
				} else {
					s.URL, s.Note = g.WorkflowURL, fmt.Sprintf(tr("等门槛: %s"), g.failing())
				}
			}
			steps = append(steps, or2(s))
		}
		st := c.envs[e.Name]
		s := Step{Stage: e.Stage, Name: fmt.Sprintf(tr("%s 上线"), e.Name), Env: e.Name}
		switch {
		case arrived == nil:
		case !c.contains(sha, c.desired(e.Name)): // arrived, then git went back to an older version
			s.Status, s.Start, s.End, s.URL, s.Note = Done, arrived.At, arrived.At, arrived.URL, fmt.Sprintf(tr("之后回滚到 %s"), c.desired(e.Name))
		case !st.Observed: // git has it; whether the cluster runs it cannot be seen from here
			s.Status, s.Start, s.URL, s.Note = Unknown, arrived.At, arrived.URL, fmt.Sprintf(tr("无法观测 · git 已是 %s"), c.desired(e.Name))
		case c.contains(sha, st.Tag) && !st.Healthy() && c.desired(e.Name) == st.Tag:
			s.Status, s.Start, s.Note = Running, arrived.At, st.Sync+"/"+st.Health
		case !c.contains(sha, st.Tag):
			s.Status, s.Start, s.Note = Running, arrived.At, fmt.Sprintf(tr("同步中 · 运行 %s"), or(st.Tag, "?")) // git has it, the cluster not yet
		default:
			s.Status, s.Start, s.End, s.URL, s.Note = Done, arrived.At, arrived.At, arrived.URL, arrived.Tag
		}
		steps = append(steps, or2(s))
	}
	return steps
}

// Failing: the names of the checks that do not pass.
func (g *Gate) Failing() string { return g.failing() }

func (g *Gate) failing() string {
	var out []string
	for _, ch := range g.Checks {
		if !ch.OK {
			out = append(out, ch.Name)
		}
	}
	return strings.Join(out, tr("、"))
}

func or2(s Step) Step {
	if s.Status == "" {
		s.Status = Waiting
	}
	return s
}

func (c *collector) jobSteps(r *ghRun, stage, fallback string, names map[string]string) []Step {
	if len(names) == 0 {
		return []Step{runStep(r, stage, fallback)}
	}
	var jobs struct {
		Jobs []ghJob `json:"jobs"`
	}
	if err := c.gh.Get(fmt.Sprintf("repos/%s/actions/runs/%d/jobs?per_page=50", c.p.Repo, r.ID), r.Status == "completed", &jobs); err != nil {
		return []Step{runStep(r, stage, fallback)}
	}
	var out []Step
	for _, j := range jobs.Jobs {
		name, ok := names[j.Name]
		if !ok {
			continue
		}
		s := Step{Stage: stage, Name: name, Status: conclusion(j.Status, j.Conclusion), Start: j.StartedAt, URL: j.HTMLURL}
		if j.Status == "completed" {
			s.End = j.CompletedAt
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return []Step{runStep(r, stage, fallback)}
	}
	return out
}

func runStep(r *ghRun, stage, name string) Step {
	s := Step{Stage: stage, Name: name, Status: conclusion(r.Status, r.Conclusion), Start: first(r.RunStartedAt, r.CreatedAt), URL: r.HTMLURL}
	if r.Status == "completed" {
		s.End = r.UpdatedAt
	}
	return s
}

func conclusion(status, concl string) string {
	if status != "completed" {
		return Running
	}
	switch concl {
	case "success":
		return Done
	case "skipped", "neutral":
		return Skip
	}
	return Failed
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func first(t ...time.Time) time.Time {
	for _, x := range t {
		if !x.IsZero() {
			return x
		}
	}
	return time.Time{}
}

func human(d time.Duration) string {
	s := int(d.Seconds())
	switch {
	case s < 0:
		return "0s"
	case s >= 86400:
		return fmt.Sprintf("%dd %dh", s/86400, s%86400/3600)
	case s >= 3600:
		return strings.TrimSuffix(fmt.Sprintf("%dh %dm", s/3600, s%3600/60), " 0m")
	case s >= 60:
		return strings.TrimSuffix(fmt.Sprintf("%dm %ds", s/60, s%60), " 0s")
	}
	return fmt.Sprintf("%ds", s)
}
