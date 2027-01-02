package loops

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/checks"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/proxies"
	"loopstrata.org/controller/status"
)

// A release, one step at a time: docs/CONTROLLER.md#releasing. A run reads the status, does what the status says already, and writes what it
// found. It never does something with a name or a number that it only just chose: that's written first, and the next run does it. So a crash
// never leaves a sandbox that nobody knows of.

var (
	// releaseLooks is how often the loop looks at an Agent whose sandboxes start or go. nextStep is after it wrote what the next run does.
	releaseLooks, nextStep = 2 * time.Second, 50 * time.Millisecond
	// servesLooks is how often it looks at an Agent that serves. Substrate has no watch, so a crash is noticed only then.
	servesLooks = 15 * time.Second
	// longestStart is how long a sandbox may take to start.
	longestStart = 120 * time.Second
	// A sandbox that didn't start is tried again after startFirst, and then twice as long each time, up to startLast.
	startFirst, startLast = 5 * time.Second, 5 * time.Minute
	// After mostCrashes in crashWindow, a sandbox is made again only after crashWait.
	crashWindow, crashWait = 10 * time.Minute, 5 * time.Minute
	// After something was taken away, no sandbox of the Agent starts for quietFor: Substrate's egress gateway can have the old policy for so long,
	// under the sandbox's name. After longestOpen, nothing waits any more for the sandboxes that can have an old connection.
	quietFor, longestOpen = 15 * time.Second, 15 * time.Minute
)

const (
	startsAtOnce = 10 // sandboxes, for all Orgs
	mostHistory  = 10 // revisions before the current one
	mostCrashes  = 3
	proofFor     = "loopstrata-broker"

	connectionsOpen = "ConnectionsOpen"
)

// starts is what this program remembers of sandboxes. A new controller knows nothing of it: it tries again at once, and waits the full time.
type starts struct {
	mu      sync.Mutex           // all of these are by space and name
	under   map[string]time.Time // since when a start is under way
	failed  map[string]attempt
	up      map[string]time.Time   // when it was last seen running, after it answered
	crashes map[string][]time.Time // of the last crashWindow
	left    map[string]time.Time   // since when no replica of agent-proxy sends requests to it
	listed  map[string]time.Time   // when it answered its start, and got requests
	hung    map[string]time.Time   // since when it counts as crashed, because its agent doesn't answer
	taken   map[string]time.Time   // since when it must go, until the status says so

	still map[types.UID]time.Time       // since when no sandbox of an Agent has more than it may
	reach map[types.UID][]drivers.Reach // what an Agent's sandboxes might reach at the last look
}

// changed notes what an Agent's sandboxes may reach, and says whether that's less than at the last look.
func (s *starts) changed(a types.UID, only []drivers.Reach) (less bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	was, known := s.reach[a]
	s.reach[a] = only
	return known && drivers.Loses(was, only)
}

// quieten begins the time in which nothing of an Agent starts. If it's `known` only from the status, it begins only if this program knows of none.
func (s *starts) quieten(a types.UID, known bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, has := s.still[a]; !has || !known {
		maps.DeleteFunc(s.still, func(_ types.UID, at time.Time) bool { return now().Sub(at) > 2*longestOpen }) // of Agents that are gone
		s.still[a] = now()
	}
}

func (s *starts) quiet(a types.UID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	at, has := s.still[a]
	return has && now().Sub(at) < quietFor
}

// mustGo remembers a sandbox until the status has it.
func (s *starts) mustGo(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, has := s.taken[key]; !has {
		s.taken[key] = now()
	}
}

// unwritten is those of the sandboxes that the status doesn't have yet. written takes them off.
func (s *starts) unwritten(space string, there map[string]drivers.Sandbox) map[string]time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]time.Time{}
	for name := range there {
		if at, has := s.taken[space+"/"+name]; has {
			out[name] = at
		}
	}
	return out
}

func (s *starts) written(space string, names map[string]time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name := range names {
		delete(s.taken, space+"/"+name)
	}
}

// attempt is a sandbox's starts that failed.
type attempt struct {
	times int
	next  time.Time
	why   error
}

// begin takes a place for a start. It's false if there's none.
func (s *starts) begin(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.under, func(_ string, at time.Time) bool { return now().Sub(at) > 2*longestStart }) // of Agents that are gone
	if _, has := s.under[key]; !has {
		if len(s.under) >= startsAtOnce {
			return false
		}
		s.under[key] = now()
	}
	return true
}

// starting says whether a start of this sandbox has a place, and nobody has seen yet how it ended.
func (s *starts) starting(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, is := s.under[key]
	return is
}

// ended gives the place back. `why` is nil if the start didn't fail.
func (s *starts) ended(key string, why error, answers bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.under, key)
	if answers {
		delete(s.failed, key)
	}
	if why != nil {
		maps.DeleteFunc(s.failed, func(_ string, a attempt) bool { return now().Sub(a.next) > 2*startLast })
		was := s.failed[key]
		s.failed[key] = attempt{was.times + 1, now().Add(min(startFirst<<min(was.times, 10), startLast)), why}
	}
}

func (s *starts) last(key string) attempt {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failed[key]
}

// running notes that a sandbox works. So a crash of it is one that nobody counted yet.
func (s *starts) running(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.up, func(_ string, at time.Time) bool { return now().Sub(at) > crashWindow }) // of Agents that are gone
	s.up[key] = now()
}

// crashed counts a crash of a sandbox that worked, once. One that crashed too often waits. A start that failed isn't one: ended has it.
func (s *starts) crashed(key, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, was := s.up[key]; !was {
		return
	}
	delete(s.up, key)
	old := func(at time.Time) bool { return now().Sub(at) > crashWindow }
	maps.DeleteFunc(s.crashes, func(_ string, all []time.Time) bool { return old(all[len(all)-1]) })
	s.crashes[key] = append(slices.DeleteFunc(s.crashes[key], old), now())
	if n := len(s.crashes[key]); n >= mostCrashes {
		s.failed[key] = attempt{next: now().Add(crashWait), why: &drivers.Error{Reason: "Crashing",
			Message: fmt.Sprintf("the sandbox %s crashed %d times in %s. It's tried again every %s", name, n, inWords(crashWindow), inWords(crashWait))}}
	}
}

// answered notes when a sandbox gets on the list of those that serve.
func (s *starts) answered(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.listed, func(_ string, at time.Time) bool { return now().Sub(at) > crashWindow })
	s.listed[key] = now()
}

// hangs marks a sandbox whose agent didn't answer since then, until it's deleted. It doesn't count if that began before the sandbox of this name
// got on the list: a replica can miss the short time without the name, and speak of the one before.
func (s *starts) hangs(key string, since time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if at, has := s.listed[key]; has && since.Before(at) && now().Sub(at) < time.Minute { // by then, each replica has asked the new one
		return false
	}
	maps.DeleteFunc(s.hung, func(_ string, at time.Time) bool { return now().Sub(at) > time.Hour }) // of Agents that are gone
	s.hung[key] = now()
	return true
}

func (s *starts) isHung(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, is := s.hung[key]
	return is
}

func (s *starts) deleted(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.hung, key)
}

func inWords(d time.Duration) string { return fmt.Sprintf("%.0f minutes", d.Minutes()) }

// unused is how long no replica has sent requests to a sandbox. forget begins again.
func (s *starts) unused(key string) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, has := s.left[key]; !has {
		maps.DeleteFunc(s.left, func(_ string, at time.Time) bool { return now().Sub(at) > time.Hour }) // of Agents that are gone
		s.left[key] = now()
	}
	return now().Sub(s.left[key])
}

func (s *starts) forget(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.left, key)
}

// release is what one run knows of an Agent's sandboxes.
type release struct {
	g         *agents
	k         *engine.Kit
	d         drivers.Sandboxes
	p         drivers.Provider
	o         *v1alpha1.Org
	live, a   *v1alpha1.Agent // the status changes in a
	space     string
	hash      string // of the revision that the Agent asks for
	judged    engine.Judged
	only      []drivers.Reach
	keys      error // what's wrong with the profiles' keys. Their hosts aren't in `only`, and nothing new is released
	traces    tracing
	there     map[string]drivers.Sandbox // the Agent's, by name
	templates []string                   // its templates, also those of an earlier Agent of this name
	notes     []string                   // what goes on beside the revision that serves
	rolling   bool                       // new sandboxes of another template take the place of all that serve
}

// newRelease finds the Agent's sandboxes, and limits what each may reach to what the Agent is allowed now. That comes before all other steps of
// an Agent, and also if nothing new may be released: a right that's taken away waits for nothing. An *Error says what of that failed. Nothing
// is started then.
func (g *agents) newRelease(ctx context.Context, k *engine.Kit, world []checks.Resource, platform *v1alpha1.Platform, o *v1alpha1.Org, live, a *v1alpha1.Agent) (*release, error) {
	r := &release{g: g, k: k, o: o, live: live, a: a, space: o.Status.Scopes["sandboxes"], there: map[string]drivers.Sandbox{}}
	if r.space == "" {
		return r, nil
	}
	spec, err := specMap(a)
	if err != nil {
		return nil, err
	}
	if r.hash, err = checks.RevisionHash(spec); err != nil {
		return nil, err
	}
	if r.traces, err = tracingOf(ctx, k, o); err != nil {
		return nil, err
	}
	if r.only, err = r.reach(ctx, world); err != nil {
		return nil, err
	}
	if r.d, r.p, err = sandboxes(ctx, k, platform); err != nil {
		return r, err
	}
	if err := engine.Ask(ctx, longestStep, "list the Agent's sandboxes", func(ctx context.Context) error {
		all, err := r.d.Sandboxes(ctx, r.p, r.space)
		if err != nil {
			return err
		}
		templates, err := r.d.Templates(ctx, r.p, r.space)
		if err != nil {
			return err
		}
		for _, s := range all {
			if numberOf(a.Name, s.Template) > 0 {
				r.there[s.Name] = s
			}
		}
		r.templates = slices.DeleteFunc(templates, func(t string) bool { return numberOf(a.Name, t) == 0 })
		return nil
	}); err != nil {
		return r, err
	}
	r.hung(ctx)
	return r, r.limit(ctx)
}

// where remembers for a moment what the replicas of agent-proxy said, since each says it for all Agents at once.
type where struct {
	mu     sync.Mutex
	at     time.Time
	states []proxies.State
}

const whereFor = 5 * time.Second

func (w *where) ask(ctx context.Context, k *engine.Kit) (states []proxies.State, at time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if now().Sub(w.at) >= whereFor {
		states, err := k.Settings.Proxies.Ask(ctx)
		if err != nil {
			states = nil // one that gives no answer could still reach the sandbox
		}
		w.at, w.states = now(), states
	}
	return w.states, w.at
}

// hung finds the sandboxes that run, and whose agent has ended or hangs. Substrate doesn't say so, but agent-proxy asks each for /healthz. Once
// every replica with a fresh view says that one doesn't answer, it counts as crashed: it leaves the list, is deleted, and is made again.
func (r *release) hung(ctx context.Context) {
	for _, name := range or(or(r.a.Status.Revisions).Current).Sandboxes {
		key := r.space + "/" + name
		if r.there[name].State != drivers.Running || r.g.starts.isHung(key) || len(r.a.Status.HeldBy) > 0 { // nobody asks it during a Hold
			continue
		}
		fresh, since := 0, time.Time{}
		states, asked := r.g.where.ask(ctx, r.k)
		for _, s := range states {
			serves, known := s.Serves(r.a.UID)
			if !known {
				continue
			}
			i := slices.IndexFunc(serves.Sandboxes, func(b proxies.Sandbox) bool { return b.Name == name && b.FailingFor > 0 })
			if fresh++; i < 0 {
				fresh = 0
				break
			}
			if at := asked.Add(-time.Duration(serves.Sandboxes[i].FailingFor) * time.Second); at.After(since) {
				since = at // the last one that began to fail
			}
		}
		if fresh > 0 && r.g.starts.hangs(key, since) {
			ctrl.LoggerFrom(ctx).Info("an agent doesn't answer, so its sandbox is made again", "org", r.a.Namespace, "agent", r.a.Name, "sandbox", name, "since", since.UTC().Format(time.RFC3339))
		}
	}
	for name, s := range r.there {
		if s.State == drivers.Running && r.g.starts.isHung(r.space+"/"+name) {
			s.State = drivers.Crashed
			r.there[name] = s
		}
	}
}

// limit gives each sandbox what the Agent may reach now. A new policy stops no connection that's open. So one that loses something must go: its
// name is in the status before its policy changes, since nothing shows later that it had more. One that gets no requests yet goes at once.
func (r *release) limit(ctx context.Context) error {
	var wrong []string
	fails := func(name string, err error) { wrong = append(wrong, name+": "+err.Error()) } // the others don't wait for this one
	ask := func(name string, do func(context.Context) error) bool {
		err := engine.Ask(ctx, longestStep, "check or limit what the sandbox "+name+" may reach", do)
		if err != nil {
			fails(name, err)
		}
		return err == nil
	}
	revs := or(r.a.Status.Revisions)
	current := or(revs.Current)
	less := r.g.starts.changed(r.a.UID, rights(r.only)) // one that crashed just before isn't there to be asked
	var limited, going []string
	for _, name := range slices.Sorted(maps.Keys(r.there)) {
		s := r.there[name]
		if !r.owns(s.Template) || s.State == drivers.Leaving {
			continue
		}
		var has []drivers.Reach
		if !ask(name, func(ctx context.Context) (err error) { has, err = r.d.Reaches(ctx, r.p, r.space, name); return err }) {
			continue
		}
		if !drivers.Loses(rights(has), r.only) {
			if s.State != drivers.Crashed {
				limited = append(limited, name)
			}
			continue
		}
		less = true
		n, listed := numberOf(r.a.Name, s.Template), slices.Contains(current.Sandboxes, name)
		i := r.at(n)
		served := n == or(current.Number) || i >= 0 && revs.History[i].Since != ""
		switch {
		case s.State == drivers.Crashed: // nothing is open there
			r.g.starts.crashed(r.space+"/"+name, name)
			going = append(going, name)
		case listed || served && s.State == drivers.Running:
			if !slices.ContainsFunc(current.Replacing, func(g v1alpha1.AgentStatusRevisionsCurrentReplacing) bool { return g.Sandbox == name }) {
				r.g.starts.mustGo(r.space + "/" + name)
			}
			limited = append(limited, name)
		default:
			going = append(going, name)
		}
	}

	var unwritten error // the policy is applied all the same
	if more := r.g.starts.unwritten(r.space, r.there); len(more) > 0 && revs.Current != nil {
		all := slices.Clone(current.Replacing)
		for _, name := range slices.Sorted(maps.Keys(more)) {
			all = append(all, v1alpha1.AgentStatusRevisionsCurrentReplacing{Sandbox: name, Since: more[name].UTC().Format(time.RFC3339)})
		}
		revs.Current.Replacing = all
		if unwritten = r.k.WriteFirst(ctx, r.live, r.a, func(s *v1alpha1.AgentStatus) { s.Revisions.Current.Replacing = all }); unwritten == nil {
			r.g.starts.written(r.space, more)
		}
	}
	for _, name := range limited {
		ask(name, func(ctx context.Context) error { return r.d.Limit(ctx, r.p, r.space, name, r.only) })
	}
	for _, name := range going {
		if err := r.remove(ctx, name); err != nil {
			fails(name, err)
			continue
		}
		delete(r.there, name)
	}
	if less {
		r.g.starts.quieten(r.a.UID, false)
	} else if len(or(revs.Current).Replacing) > 0 {
		r.g.starts.quieten(r.a.UID, true)
	}
	if unwritten != nil {
		return unwritten // the loop runs again
	}
	if len(wrong) > 0 {
		return &drivers.Error{Reason: "EgressNotApplied", Again: true, Message: "these sandboxes may still reach what was taken away: " + strings.Join(wrong, "; ")}
	}
	return nil
}

// rights is what a sandbox may reach without the platform's own addresses. If one of those changes, nothing was taken away: a roll follows. The
// broker's has the proof, which no profile can ask for. The trace store's has a key whose name is made from its host.
func rights(all []drivers.Reach) []drivers.Reach {
	return slices.DeleteFunc(slices.Clone(all), func(r drivers.Reach) bool {
		return len(r.Hosts) > 0 && len(r.Add) > 0 && !slices.ContainsFunc(r.Add, func(a drivers.Added) bool {
			return a.Proof != proofFor && (a.Secret == nil || a.Secret.Name != tracesSecret || a.Secret.Key != keyFor(a.Header, r.Hosts[0]))
		})
	})
}

// replacing is since when each sandbox must go.
func (r *release) replacing() map[string]time.Time {
	out := map[string]time.Time{}
	for _, g := range or(or(r.a.Status.Revisions).Current).Replacing {
		at, err := time.Parse(time.RFC3339, g.Since)
		if err != nil {
			at = time.Time{} // only the controller writes it. If it can't be read, it has waited long enough
		}
		out[g.Sandbox] = at
	}
	return out
}

// goes takes names off `replacing`: no old connection can be open there any more.
func (r *release) goes(gone func(name string) bool) {
	c := r.a.Status.Revisions.Current
	c.Replacing = slices.DeleteFunc(slices.Clone(c.Replacing), func(g v1alpha1.AgentStatusRevisionsCurrentReplacing) bool { return gone(g.Sandbox) })
	if len(c.Replacing) == 0 {
		c.Replacing = nil
	}
}

// overdue ends the old connections of sandboxes that must go, and that nothing could replace in time. One after the other leaves the list, is
// suspended, and starts again. That cuts off requests, and an Agent with one replica is away for that moment.
func (r *release) overdue(ctx context.Context) {
	c := r.a.Status.Revisions.Current
	since := r.replacing()
	held := len(r.a.Status.HeldBy) > 0
	for _, name := range slices.Sorted(maps.Keys(since)) {
		over := now().Sub(since[name]) - longestOpen
		s, there := r.there[name]
		if !there || over < 0 {
			continue
		}
		if slices.Contains(c.Sandboxes, name) {
			if held || len(c.Sandboxes) >= replicas(r.a) || over > longestStart { // the one before is back, or doesn't come back
				c.Sandboxes = slices.DeleteFunc(slices.Clone(c.Sandboxes), func(n string) bool { return n == name })
			}
			continue // it's stopped once the status is written
		}
		if s.Template != c.Template || r.enough() {
			continue // clean deletes it
		}
		if err := engine.Ask(ctx, longestStep, "stop the sandbox "+name, func(ctx context.Context) error { return r.d.Stop(ctx, r.p, r.space, name) }); err != nil {
			if err = r.remove(ctx, name); err != nil {
				r.notes = append(r.notes, "the sandbox "+name+" isn't stopped yet: "+err.Error())
				continue
			}
			delete(r.there, name)
			continue
		}
		s.State = drivers.Stopped
		r.there[name] = s
		if !r.g.starts.quiet(r.a.UID) {
			r.goes(func(n string) bool { return n == name })
		}
	}
}

// enough says whether the revision that serves has all its sandboxes without those that must go.
func (r *release) enough() bool {
	since, n := r.replacing(), 0
	for _, name := range r.a.Status.Revisions.Current.Sandboxes {
		if _, must := since[name]; !must {
			n++
		}
	}
	return n >= replicas(r.a)
}

// numberOf is the number in a template's name, `<agent>--v<number>-<hash>`. It's 0 for another Agent's. No Agent's name has `--`.
func numberOf(agent, template string) int64 {
	rest, ok := strings.CutPrefix(template, agent+"--v")
	if !ok {
		return 0
	}
	digits, _, ok := strings.Cut(rest, "-")
	n, err := strconv.ParseInt(digits, 10, 64)
	if !ok || err != nil || n < 1 {
		return 0
	}
	return n
}

// owns says whether a template is of this very Agent. Its first number is above every number that was there, so one in its status is its own.
func (r *release) owns(template string) bool {
	n, revs := numberOf(r.a.Name, template), or(r.a.Status.Revisions)
	return n > 0 && (n == or(or(revs.Current).Number) || n == or(or(revs.Candidate).Number) ||
		slices.ContainsFunc(revs.History, func(h v1alpha1.AgentStatusRevisionsHistory) bool { return or(h.Number) == n }))
}

// --- one run ---

// run does the next steps, and judges RevisionReady and GatePassed. `may` says whether something new may be released.
func (r *release) run(ctx context.Context, judged engine.Judged, may bool) time.Duration {
	r.judged = judged
	if r.a.Status.Revisions == nil {
		r.a.Status.Revisions = &v1alpha1.AgentStatusRevisions{}
	}
	revs := r.a.Status.Revisions
	defer func() {
		if revs.Current == nil && revs.Candidate == nil && len(revs.History) == 0 {
			r.a.Status.Revisions = nil
		}
		if must := or(revs.Current).Replacing; len(must) > 0 {
			text := fmt.Sprintf("%d of its sandboxes can still have a connection to what was taken away, and will be replaced", len(must))
			if j := judged["RevisionReady"]; j.Status == status.False {
				r.notes = append(r.notes, text)
			} else {
				if j.Message != "" {
					text += ". " + j.Message
				}
				judged["RevisionReady"] = status.Judged{Status: status.Unknown, Reason: connectionsOpen, Message: text}
			}
		}
		if j := judged["RevisionReady"]; len(r.notes) > 0 && j.Status != "" {
			j.Message = strings.TrimPrefix(j.Message+". "+strings.Join(r.notes, ". "), ". ")
			judged["RevisionReady"] = j
		}
	}()

	to := "" // the template of a roll, if one is due
	if c := revs.Current; c != nil && c.Hash == r.hash && c.Template != r.templateFor(*c.Number) && may && len(r.a.Status.HeldBy) == 0 {
		to, r.rolling = r.templateFor(*c.Number), true
	}
	look := cmp.Or(r.clean(ctx), agentIdle)
	if c := revs.Current; c != nil { // it goes on, whatever becomes of the next one
		look = min(look, servesLooks)
		listed, must := slices.Clone(c.Sandboxes), len(c.Replacing)
		if must > 0 {
			look = min(look, agentLooks)
			if r.g.starts.quiet(r.a.UID) {
				look = min(look, releaseLooks)
				r.notes = append(r.notes, "no sandbox starts for some seconds, until the old policy is forgotten")
			} else {
				r.goes(func(name string) bool { _, there := r.there[name]; return !there })
			}
			r.overdue(ctx)
			if !slices.Equal(c.Sandboxes, listed) {
				return nextStep // the names are off the list first
			}
		}
		up, why := r.keep(ctx, *c.Number, c.Template, c.Hash, replicas(r.a), &c.Sandboxes)
		if !slices.Equal(c.Sandboxes, listed) || len(c.Replacing) != must {
			look = min(look, nextStep)
		} else if !up {
			look = min(look, releaseLooks)
		}
		if c.Hash == r.hash {
			switch {
			case len(c.Sandboxes) > 0 && !isCrashing(why):
				judged.True("RevisionReady")
				if why != nil {
					r.notes = append(r.notes, why.Error())
				}
			case why != nil:
				_ = judged.Judge("RevisionReady", why) // the loop looks again by itself
			default:
				r.waiting("its sandboxes start again")
			}
			judged.True("GatePassed")  // it did before it served, or it had none
			if revs.Candidate != nil { // the change was taken back
				r.giveUp()
				return nextStep
			}
			if to != "" {
				look = min(look, r.roll(ctx, to))
			}
			return look
		}
	}
	switch {
	case len(r.a.Status.HeldBy) > 0:
		r.waiting("a Hold stops it, so nothing is started")
		return look
	case !may:
		return look
	case slices.ContainsFunc(r.a.Spec.Evals, func(e v1alpha1.AgentEval) bool { return or(e.Blocks) }):
		judged.False("RevisionReady", "NotInThisVersion", "an Eval blocks this revision, and the controller can't run Evals yet. So the revision isn't started")
		return look
	}
	return min(look, r.next(ctx))
}

// roll brings the revision that serves to a new template, whose sandboxes start beside the old ones. The template's name has the revision's
// number, which the status has already. So the next controller knows whose they are.
func (r *release) roll(ctx context.Context, to string) time.Duration {
	c := r.a.Status.Revisions.Current
	var on []string // no status has them before the switch, so each run asks all of them
	up, why := r.keep(ctx, *c.Number, to, c.Hash, replicas(r.a), &on)
	switch {
	case why != nil:
		if r.judged["RevisionReady"].Status == status.True {
			r.judged.False("RevisionReady", "RollFailed", "the platform's part changed, and a sandbox with the new one doesn't start: "+why.Error())
		} else {
			r.notes = append(r.notes, "a sandbox with the platform's new part doesn't start either: "+why.Error())
		}
		return releaseLooks
	case !up:
		r.notes = append(r.notes, fmt.Sprintf("the platform's part changed, so new sandboxes start: %d of %d answer", len(on), replicas(r.a)))
		return releaseLooks
	}
	c.Template, c.Sandboxes = to, on
	return nextStep
}

// next brings the candidate one step on.
func (r *release) next(ctx context.Context) time.Duration {
	revs := r.a.Status.Revisions
	c := revs.Candidate
	if c != nil && c.Hash != r.hash {
		r.giveUp()
		return nextStep
	}
	if c == nil {
		n := r.newNumber()
		if i := slices.IndexFunc(revs.History, func(h v1alpha1.AgentStatusRevisionsHistory) bool { return h.Hash == r.hash }); i >= 0 {
			n = *revs.History[i].Number // it was here before. It stays in the history until it serves, so that its times aren't lost
		} else if last := len(revs.History) - 1; last+1 >= mostHistory && r.has(*revs.History[last].Number) {
			// The oldest would leave the list, and with it the knowledge that these sandboxes are the Agent's.
			r.waiting("the sandboxes of version %d must go first", *revs.History[last].Number)
			return releaseLooks
		}
		revs.Candidate = &v1alpha1.AgentStatusRevisionsCandidate{Number: &n, Image: r.a.Spec.Image, Hash: r.hash, Template: r.templateFor(n), Port: port(r.a), Gate: "Pending"}
		r.waiting("version %d starts", n)
		return nextStep
	}
	if name := r.templateFor(*c.Number); c.Template != name {
		c.Template, c.Sandboxes, c.Gate = name, nil, "Pending"
		r.waiting("version %d starts again, since the platform's part changed", *c.Number)
		return nextStep
	}

	want := 1 // the first one shows whether it starts at all
	if c.Gate == "Passed" {
		want = replicas(r.a)
	}
	up, why := r.keep(ctx, *c.Number, c.Template, c.Hash, want, &c.Sandboxes)
	switch {
	case why != nil:
		_ = r.judged.Judge("RevisionReady", why) // the loop looks again by itself
		return releaseLooks
	case !up:
		r.waiting("version %d starts: %d of %d sandboxes answer", *c.Number, len(c.Sandboxes), replicas(r.a))
		return releaseLooks
	case c.Gate != "Passed":
		c.Gate = "Passed" // no Eval blocks it
		r.waiting("version %d starts: its first sandbox answers", *c.Number)
		return nextStep
	}
	r.change()
	r.judged.True("RevisionReady")
	r.judged.True("GatePassed")
	return nextStep
}

// change is the switch: one write of the status, which either happens or doesn't.
func (r *release) change() {
	revs, at := r.a.Status.Revisions, now().UTC().Format(time.RFC3339)
	c, was := revs.Candidate, revs.Current
	revs.Current = &v1alpha1.AgentStatusRevisionsCurrent{Number: c.Number, Image: c.Image, Hash: c.Hash, Template: c.Template, Port: c.Port, Sandboxes: c.Sandboxes, Since: at,
		Replacing: or(was).Replacing}
	revs.Candidate = nil
	if before := r.takeOut(*c.Number); before.Since != "" {
		revs.Current.Returned = new(true)
	}
	if was == nil {
		return
	}
	for i := range revs.History {
		revs.History[i].Ready = nil // only the newest one that served keeps its template
	}
	r.remember(v1alpha1.AgentStatusRevisionsHistory{Number: was.Number, Image: was.Image, Hash: was.Hash, Template: was.Template, Gate: "Passed", Since: was.Since, Until: at, Ready: new(true)})
}

// giveUp puts the candidate in the history with the gate that it had. So its number isn't used for another, and its sandboxes go. If it served
// before, it's there already.
func (r *release) giveUp() {
	c := r.a.Status.Revisions.Candidate
	r.a.Status.Revisions.Candidate = nil
	if i := r.at(*c.Number); i >= 0 && r.a.Status.Revisions.History[i].Since != "" {
		return
	}
	r.takeOut(*c.Number)
	r.remember(v1alpha1.AgentStatusRevisionsHistory{Number: c.Number, Image: c.Image, Hash: c.Hash, Template: c.Template, Gate: c.Gate})
	r.waiting("version %d was given up, since the Agent changed", *c.Number)
}

func (r *release) at(number int64) int {
	return slices.IndexFunc(r.a.Status.Revisions.History, func(h v1alpha1.AgentStatusRevisionsHistory) bool { return or(h.Number) == number })
}

func (r *release) takeOut(number int64) (out v1alpha1.AgentStatusRevisionsHistory) {
	revs := r.a.Status.Revisions
	if i := r.at(number); i >= 0 {
		out = revs.History[i]
		revs.History = slices.Delete(slices.Clone(revs.History), i, i+1)
	}
	return out
}

func (r *release) remember(h v1alpha1.AgentStatusRevisionsHistory) {
	revs := r.a.Status.Revisions
	revs.History = append([]v1alpha1.AgentStatusRevisionsHistory{h}, revs.History...)
	revs.History = revs.History[:min(len(revs.History), mostHistory)]
}

// newNumber is one that nothing has had: not this Agent, and not an earlier one of its name.
func (r *release) newNumber() int64 {
	revs := or(r.a.Status.Revisions)
	all := []int64{or(or(revs.Current).Number)}
	for _, h := range revs.History {
		all = append(all, or(h.Number))
	}
	for _, t := range r.templates {
		all = append(all, numberOf(r.a.Name, t))
	}
	for _, s := range r.there {
		all = append(all, numberOf(r.a.Name, s.Template))
	}
	return slices.Max(all) + 1
}

// has says whether a revision still has sandboxes.
func (r *release) has(number int64) bool {
	for _, s := range r.there {
		if numberOf(r.a.Name, s.Template) == number {
			return true
		}
	}
	return false
}

// uses says whether a template still has sandboxes. After a roll, a revision has had two.
func (r *release) uses(template string) bool {
	for _, s := range r.there {
		if s.Template == template {
			return true
		}
	}
	return false
}

// waiting says what goes on, if nothing is wrong.
func (r *release) waiting(format string, args ...any) {
	if _, there := r.judged["RevisionReady"]; !there {
		r.judged["RevisionReady"] = waits(format, args...)
	}
}

// --- sandboxes ---

func replicas(a *v1alpha1.Agent) int { return int(max(a.Spec.Replicas, 1)) }

func port(a *v1alpha1.Agent) int64 { return cmp.Or(a.Spec.Port, 8080) }

// place is a sandbox's number: 1 for the one with the template's name, and n for `<template>-<n>`.
func place(template, name string) int {
	if name == template {
		return 1
	}
	n, _ := strconv.Atoi(strings.TrimPrefix(name, template+"-"))
	return n
}

// targets is the names of the `count` sandboxes that a template should have: first those on the list, then others that are there, then new ones
// with the lowest numbers that are free. One that must go isn't among them, unless a roll replaces it anyway.
func (r *release) targets(template string, list []string, count int, all bool) (names []string) {
	must := r.replacing()
	var others []string
	for name, s := range r.there {
		if _, goes := must[name]; s.Template == template && !slices.Contains(list, name) && !goes && s.State != drivers.Leaving {
			others = append(others, name)
		}
	}
	for _, name := range list {
		if _, goes := must[name]; !goes || all {
			names = append(names, name)
		}
	}
	order := func(a, b string) int { return cmp.Compare(place(template, a), place(template, b)) }
	slices.SortFunc(names, order)
	slices.SortFunc(others, order)
	names = append(names, others...)
	for n := 1; len(names) < count; n++ {
		name := template
		if n > 1 {
			name = fmt.Sprintf("%s-%d", template, n)
		}
		_, there := r.there[name]
		if _, goes := must[name]; !there && !goes && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names[:count]
}

func isCrashing(err error) bool {
	e, is := errors.AsType[*drivers.Error](err)
	return is && e.Reason == "Crashing"
}

// keep has `count` sandboxes of a template, and their names in `list` once they answer. A name leaves the list before anything is done with its
// sandbox: agent-proxy sends to those on the list, and any request would start a stopped one. It's true once all answer. `why` is why one didn't.
// The others leave the list then, and clean deletes them later: too many, or from before something was taken away.
func (r *release) keep(ctx context.Context, number int64, template, hash string, count int, list *[]string) (up bool, why error) {
	on := slices.DeleteFunc(slices.Clone(*list), func(name string) bool { return r.there[name].State != drivers.Running })
	if len(on) < len(*list) {
		*list = on
		return false, nil // the next run makes them again
	}
	up = true
	names := r.targets(template, on, count, r.rolling && template == or(r.a.Status.Revisions.Current).Template)
	for _, name := range names {
		if slices.Contains(on, name) {
			r.g.starts.running(r.space + "/" + name)
			continue
		}
		answers, err := false, error(nil)
		if len(r.a.Status.HeldBy) == 0 && !r.g.starts.quiet(r.a.UID) {
			if err = r.haveTemplate(ctx, number, template, hash); err == nil {
				answers, err = r.start(ctx, name, template)
			}
		}
		if why == nil || isCrashing(err) {
			why = err
		}
		if answers {
			on = append(on, name)
			r.g.starts.answered(r.space + "/" + name)
		}
		up = up && answers
	}
	if up {
		on = slices.DeleteFunc(on, func(name string) bool { return !slices.Contains(names, name) })
	}
	if !slices.Equal(on, *list) {
		slices.SortFunc(on, func(a, b string) int { return cmp.Compare(place(template, a), place(template, b)) })
		*list = on
	}
	return up, why
}

// haveTemplate makes a template that isn't there. One that's there stays as it is, also if this version of the controller would make another: its
// name says that it's of this Agent and has these values.
func (r *release) haveTemplate(ctx context.Context, number int64, name, hash string) error {
	if slices.Contains(r.templates, name) {
		return nil
	}
	if hash != r.hash || name != r.templateFor(number) { // the status hasn't all that's in it
		return &drivers.Error{Reason: "StartFailed", Message: "the template " + name + " is gone, and can't be made again. Change the Agent to release a new version"}
	}
	made, err := r.template(name)
	if err != nil {
		return err
	}
	if err := engine.Ask(ctx, longestStep, "keep the template "+made.Name, func(ctx context.Context) error { return r.d.KeepTemplate(ctx, r.p, r.space, made) }); err != nil {
		return err
	}
	r.templates = append(r.templates, name)
	return nil
}

// ask calls the driver's Start once.
func (r *release) ask(ctx context.Context, name, template string) (answers bool, err error) {
	err = engine.Ask(ctx, longestStep, "start the sandbox "+name, func(ctx context.Context) (err error) {
		answers, err = r.d.Start(ctx, r.p, r.space, drivers.Start{Name: name, Template: template, Only: r.only, Within: longestStart})
		return err
	})
	return answers && err == nil, err
}

// whyNotStarted asks the driver why a start of ours ended in a crash. A start goes on between the calls of Start, so the sandbox can be seen as
// crashed before the driver has said why, and Remove would make it forget that. It's nil if the driver doesn't know yet.
func (r *release) whyNotStarted(ctx context.Context, name, template string) error {
	_, err := r.ask(ctx, name, template)
	if e, is := errors.AsType[*drivers.Error](err); is && e.Reason == "Crashed" { // the driver has nothing more to say
		return &drivers.Error{Reason: "StartFailed", Message: "the agent in the sandbox " + name + " ended before it was seen to answer"}
	}
	return err
}

// start does the next step of one sandbox's start.
func (r *release) start(ctx context.Context, name, template string) (answers bool, why error) {
	key := r.space + "/" + name
	last := r.g.starts.last(key)
	if _, there := r.there[name]; !there {
		r.g.starts.deleted(key) // somebody else did it
	}
	switch state := r.there[name].State; {
	case state == drivers.Crashed:
		if r.g.starts.starting(key) {
			why := r.whyNotStarted(ctx, name, template)
			if why == nil {
				return false, last.why // the driver still asks: the next run looks again
			}
			r.g.starts.ended(key, why, false)
		}
		r.g.starts.crashed(key, name)
		return false, cmp.Or(r.remove(ctx, name), r.g.starts.last(key).why)
	case state == drivers.Leaving, state != drivers.Running && now().Before(last.next):
		return false, last.why
	case state != drivers.Running && !r.g.starts.begin(key):
		r.notes = append(r.notes, fmt.Sprintf("%s waits for a place: %d sandboxes start at the same time at most", name, startsAtOnce))
		return false, last.why
	}
	answers, err := r.ask(ctx, name, template)
	if answers || err != nil {
		r.g.starts.ended(key, err, answers)
	}
	if answers {
		r.g.starts.running(key)
		return true, nil
	}
	return false, cmp.Or(err, last.why) // while it's tried again, the status says what went wrong
}

func (r *release) remove(ctx context.Context, name string) error {
	err := engine.Ask(ctx, longestStep, "delete the sandbox "+name, func(ctx context.Context) error { return r.d.Remove(ctx, r.p, r.space, name) })
	if err == nil {
		r.g.starts.forget(r.space + "/" + name)
		r.g.starts.deleted(r.space + "/" + name)
		r.g.starts.ended(r.space+"/"+name, nil, false)
	}
	return err
}

// clean deletes what serves no more: an earlier revision's sandboxes, those from before a roll, and those above `replicas`. One that never served
// goes at once. One that may have served waits until every replica of the proxy sends the Agent's requests elsewhere, and then for the longest
// request. If a replica doesn't say so, it stays: that costs capacity, and cuts off nobody. Only one that has had to go for longestOpen waits no
// longer, since it can have an old connection. It gives when to look again, and 0 if nothing is left.
func (r *release) clean(ctx context.Context) (look time.Duration) {
	revs := r.a.Status.Revisions
	current, candidate := or(revs.Current), or(revs.Candidate)
	next := "" // the template of a roll. It's empty if the revision that serves isn't the one that's asked for
	if revs.Current != nil && current.Hash == r.hash {
		next = r.templateFor(*current.Number)
	}
	must, wanted := r.replacing(), slices.Clone(current.Sandboxes)
	if revs.Current != nil {
		wanted = append(wanted, r.targets(current.Template, current.Sandboxes, replicas(r.a), r.rolling)...)
	}
	if next != "" && next != current.Template {
		wanted = append(wanted, r.targets(next, nil, replicas(r.a), false)...)
	}
	var waiting, going []string
	for _, name := range slices.Sorted(maps.Keys(r.there)) {
		t := r.there[name].Template
		since, goes := must[name]
		if !r.owns(t) || t == candidate.Template && !goes || slices.Contains(wanted, name) {
			r.g.starts.forget(r.space + "/" + name)
			continue
		}
		if goes && (r.there[name].State == drivers.Crashed || now().Sub(since) >= longestOpen) {
			if r.there[name].State == drivers.Crashed || t != current.Template || r.enough() {
				going = append(going, name)
			}
			continue // or overdue stops it
		}
		n := numberOf(r.a.Name, t)
		if i := r.at(n); n == or(current.Number) || i >= 0 && revs.History[i].Since != "" {
			waiting = append(waiting, name)
		} else {
			going = append(going, name)
		}
	}
	if len(waiting) > 0 {
		free, why := r.unused(ctx, current.Template, waiting)
		going = append(going, free...)
		if why != "" {
			r.notes = append(r.notes, "sandboxes that serve no more stay for now: "+why)
			look = agentLooks
		}
	}
	for _, name := range going {
		if err := r.remove(ctx, name); err != nil {
			r.notes = append(r.notes, "the sandbox "+name+" isn't deleted yet: "+err.Error())
			look = releaseLooks
			continue
		}
		delete(r.there, name)
	}

	for _, t := range slices.Clone(r.templates) {
		if !r.owns(t) || t == current.Template || t == candidate.Template || t == next || r.uses(t) ||
			slices.ContainsFunc(revs.History, func(h v1alpha1.AgentStatusRevisionsHistory) bool { return h.Template == t && or(h.Ready) }) {
			continue
		}
		if engine.Ask(ctx, longestStep, "delete the template "+t, func(ctx context.Context) error { return r.d.RemoveTemplate(ctx, r.p, r.space, t) }) == nil {
			r.templates = slices.DeleteFunc(r.templates, func(x string) bool { return x == t })
		} // or the next run does it: a template that's left harms nobody
	}
	return look
}

// unused gives those of the sandboxes that no request can be under way at, and `why` for the others. `to` is the template that serves: a replica
// that says another one hasn't seen the change yet.
func (r *release) unused(ctx context.Context, to string, names []string) (free []string, why string) {
	states, err := r.k.Settings.Proxies.Ask(ctx)
	if err != nil {
		why = "a replica of agent-proxy doesn't say where it sends requests: " + strings.ReplaceAll(err.Error(), "\n", "; ")
	}
	for _, name := range names {
		key, sends := r.space+"/"+name, err != nil
		for _, s := range states {
			serves, known := s.Serves(r.a.UID)
			if known && serves.Template == to && !serves.Sends(name) {
				continue
			}
			sends = true
			why = cmp.Or(why, "the replica "+s.Replica+" of agent-proxy can still send requests there")
		}
		switch {
		case sends:
			r.g.starts.forget(key)
		case r.g.starts.unused(key) < r.k.Settings.LongestRequest:
			why = cmp.Or(why, "requests that began before the change can still be under way")
		default:
			free = append(free, name)
		}
	}
	return free, why
}

// --- what a sandbox gets ---

// platforms is the platform's part of a template, whose hash is in the template's name. The Agent's uid is in it, so an earlier Agent of the
// same name never had the same template.
func (r *release) platforms() []any {
	return []any{r.a.UID, r.k.Settings.Broker, r.traces.address, r.traces.names()}
}

func (r *release) templateFor(number int64) string {
	return fmt.Sprintf("%s--v%d-%s", r.a.Name, number, hashOf(r.platforms())[:6])
}

func (r *release) template(name string) (drivers.Template, error) {
	settings := r.a.Spec.Settings
	if settings == nil {
		settings = map[string]any{}
	}
	text, err := json.Marshal(settings)
	if err != nil {
		return drivers.Template{}, err
	}
	broker := strings.TrimSuffix(r.k.Settings.Broker, "/")
	env := map[string]string{
		"AGENT_SETTINGS": string(text), "MODEL_URL": broker + "/model", "MCP_URL": broker + "/mcp", "LOOPSTRATA_REVISION": r.hash, "OTEL_SERVICE_NAME": r.a.Name,
		"OTEL_INSTRUMENTATION_GENAI_CAPTURE_CONTENT": "NO_CONTENT",
	}
	if r.traces.address != "" {
		env["OTEL_EXPORTER_OTLP_ENDPOINT"] = r.traces.address
		var headers []string
		for _, h := range r.traces.names() { // the egress gateway replaces a header, and adds none
			headers = append(headers, h+"=none")
		}
		env["OTEL_EXPORTER_OTLP_HEADERS"] = strings.Join(headers, ",")
	}
	amount := func(v any, usual string) (resource.Quantity, error) {
		if v == nil {
			v = usual
		}
		return resource.ParseQuantity(fmt.Sprint(v))
	}
	limits := or(r.a.Spec.Resources)
	cpu, err1 := amount(limits.CPU, "1")
	memory, err2 := amount(limits.Memory, "1Gi")
	// The start itself may take longer than the agent: a node can need the image first.
	return drivers.Template{Name: name, Image: r.a.Spec.Image, Port: int(port(r.a)), Ready: "/readyz", Env: env, CPU: cpu.MilliValue(), Memory: memory.Value(),
		Within: longestStart * 3 / 4}, errors.Join(err1, err2)
}

// tracing is where an Org's agents send their traces, and the keys for it, by header.
type tracing struct {
	address string
	keys    map[string]string
}

func (t tracing) names() []string { return slices.Sorted(maps.Keys(t.keys)) }

// tracingOf reads what the Org's loop wrote. A Secret of somebody else's is none.
func tracingOf(ctx context.Context, k *engine.Kit, o *v1alpha1.Org) (tracing, error) {
	s := &corev1.Secret{}
	if err := k.Live.Get(ctx, types.NamespacedName{Namespace: o.Name, Name: tracesSecret}, s); apierrors.IsNotFound(err) || apierrors.IsForbidden(err) {
		return tracing{}, nil // Forbidden: the Org's namespace isn't set up yet
	} else if err != nil {
		return tracing{}, err
	}
	u, err := url.Parse(s.Annotations[addressAnnotation])
	if engine.Ours(s, o.UID, tracesSecret) != nil || err != nil || u.Hostname() == "" || u.Hostname() != s.Annotations[drivers.HostsAnnotation] {
		return tracing{}, nil
	}
	t := tracing{u.String(), map[string]string{}}
	for key := range s.Data {
		if header, ok := strings.CutSuffix(key, keyFor("", u.Hostname())); ok {
			t.keys[header] = key
		}
	}
	return t, nil
}

// platformReach is the way to one address of the platform's own, with its port if it names one.
func platformReach(address string, add []drivers.Added) (drivers.Reach, error) {
	unread := errors.New("an address of the platform's can't be read")
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" {
		return drivers.Reach{}, unread
	}
	to := drivers.Reach{Hosts: []string{strings.ToLower(u.Hostname())}, Plain: u.Scheme == "http", Add: add}
	if u.Port() != "" {
		n, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || n == 0 { // a larger number would become another port
			return drivers.Reach{}, unread
		}
		to.Ports = []int{int(n)}
	}
	return to, nil
}

// reach is all that the Agent's sandboxes may connect to now: the broker, the trace store, and the profiles that the policy in force grants or
// the Org has by default. Never what the Agent only asks for.
func (r *release) reach(ctx context.Context, world []checks.Resource) ([]drivers.Reach, error) {
	broker, err := platformReach(r.k.Settings.Broker, []drivers.Added{{Header: "Authorization", Prefix: "Bearer ", Proof: proofFor}})
	if err != nil {
		return nil, err
	}
	out := []drivers.Reach{broker}
	if r.traces.address != "" {
		var add []drivers.Added
		for _, h := range r.traces.names() {
			add = append(add, drivers.Added{Header: h, Secret: &drivers.SecretKey{Namespace: r.o.Name, Name: tracesSecret, Key: r.traces.keys[h]}})
		}
		to, err := platformReach(r.traces.address, add)
		if err != nil {
			return nil, err
		}
		out = append(out, to)
	}

	_, inForce, err := policyOf(ctx, r.k, r.o)
	if _, known := errors.AsType[*drivers.Error](err); err != nil && !known {
		return nil, err
	} else if err != nil {
		inForce = nil
	}
	granted := profilesFor(r.o, r.a, inForce)
	asks := r.a.Spec.Egress
	if len(asks) == 0 {
		asks = r.o.Spec.DefaultEgress
	}
	var profiles []*v1alpha1.EgressProfile
	for _, name := range slices.Sorted(slices.Values(asks)) {
		p := &v1alpha1.EgressProfile{}
		if err := r.k.Get(ctx, types.NamespacedName{Name: name}, p); apierrors.IsNotFound(err) || !slices.Contains(granted, name) {
			continue
		} else if err != nil {
			return nil, err
		}
		raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(p)
		if err != nil {
			return nil, err
		}
		judged, _, err := engine.CheckIn(world, p)
		if err != nil {
			return nil, err
		}
		if _, wrong := judged["Valid"]; !wrong && len(checks.Outside(checks.Resource(raw), r.o.Name)) == 0 {
			profiles = append(profiles, p)
		}
	}
	with, err := r.addKeys(ctx, merged(out, profiles, r.k.Namespace, r.a.Name))
	return append(out, with...), err
}

// profilesFor is the profiles that an Agent may have: its Org's default ones, and those that the policy in force grants to this very Agent.
func profilesFor(o *v1alpha1.Org, a *v1alpha1.Agent, inForce *policyRecord) []string {
	granted := slices.Clone(o.Spec.DefaultEgress)
	if inForce != nil && inForce.Agents[a.Name] == a.UID {
		granted = append(granted, inForce.rightsOf(a.Name, nil).Egress...)
	}
	return granted
}

// serviceOf is one name for a Service that has two: name.namespace.svc, and the same with .cluster.local.
func serviceOf(host string) string {
	host = strings.ToLower(host)
	if s := strings.TrimSuffix(host, ".cluster.local"); strings.HasSuffix(s, ".svc") {
		return s
	}
	return host
}

// destination is one host at one port.
type destination struct {
	plain bool
	host  string
	port  int
}

// merged is the profiles' rules as one list. A host to which two of them add different credentials is left out, and so is one of the platform's
// own: no profile may change what's added there. A credential's Secret is the one in `namespace` that a Platform admin made: addKeys.
func merged(own []drivers.Reach, profiles []*v1alpha1.EgressProfile, namespace, agent string) []drivers.Reach {
	usual := func(plain bool, ports []int) []int {
		switch {
		case len(ports) > 0:
			return ports
		case plain:
			return []int{80}
		}
		return []int{443}
	}
	taken := map[string]bool{}
	for _, o := range own {
		taken[serviceOf(o.Hosts[0])] = true
	}
	adds, clash := map[destination]*drivers.Added{}, map[destination]bool{}
	for _, p := range profiles {
		for _, rule := range p.Spec.Rules {
			var add *drivers.Added
			if c := rule.Credential; c != nil {
				add = &drivers.Added{Header: c.Header, Prefix: or(c.Prefix), Secret: &drivers.SecretKey{Namespace: namespace, Name: strings.ReplaceAll(c.Secret.Name, "{agent}", agent), Key: c.Secret.Key}}
			}
			for plain, to := range map[bool]*v1alpha1.Destination{false: rule.HTTPS, true: rule.HTTP} {
				if to == nil {
					continue
				}
				var ports []int
				for _, n := range to.Ports {
					ports = append(ports, int(n))
				}
				for _, host := range to.Hosts {
					for _, n := range usual(plain, ports) {
						at := destination{plain, serviceOf(host), n}
						old, there := adds[at]
						switch {
						case taken[at.host]:
						case !there || old == nil:
							adds[at] = add
						case add != nil && hashOf(old) != hashOf(add):
							clash[at] = true
						}
					}
				}
			}
		}
	}
	// Hosts with the same port and the same credential share a rule. The order is always the same, so that nothing is written without a change.
	groups := map[string]*drivers.Reach{}
	for _, at := range slices.SortedFunc(maps.Keys(adds), func(a, b destination) int { return cmp.Or(cmp.Compare(a.host, b.host), cmp.Compare(a.port, b.port)) }) {
		if clash[at] {
			continue
		}
		key := hashOf([]any{at.plain, at.port, adds[at]})
		if groups[key] == nil {
			groups[key] = &drivers.Reach{Plain: at.plain, Ports: []int{at.port}}
			if adds[at] != nil {
				groups[key].Add = []drivers.Added{*adds[at]}
			}
		}
		groups[key].Hosts = append(groups[key].Hosts, at.host)
	}
	var out []drivers.Reach
	for _, key := range slices.Sorted(maps.Keys(groups)) {
		out = append(out, *groups[key])
	}
	return out
}

func specMap(a *v1alpha1.Agent) (map[string]any, error) {
	raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(a)
	if err != nil {
		return nil, err
	}
	spec, _ := raw["spec"].(map[string]any)
	return spec, nil
}
