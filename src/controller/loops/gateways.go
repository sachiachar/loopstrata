package loops

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/catalogue"
	"loopstrata.org/controller/checks"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/status"
)

// Gateways keeps the configuration of each gateway, and judges the Platform's GatewaysDeployed. docs/CONTROLLER.md#gateways.
//
// A gateway is a provider and a part, models or tools. One serves several Orgs, and has one configuration. The loop renders it from what was
// accepted only: the policy in policy-<org>, Tools whose operations were found, and Agents with an identity client. It deploys one at a time,
// and a change meanwhile goes into the next. A deploy is live only when the gateway says that each copy has it.
//
// If a deploy fails, the loop finds the Org whose change makes it fail, and deploys again without that change. It still takes away what the
// change takes away. The records live-… in the controller's namespace say what's live and what's being deployed: they're written before
// each deploy, so a new controller knows. The loop writes no other status than GatewaysDeployed. The loops of AccessPolicies and
// Tools judge Published from these records (atGateway).
//
// A change that only adds rights waits for others, to share a deploy. One that takes a right away doesn't wait: it's deployed at once, and
// replaces a deploy that isn't live yet. Until a later deploy is live, a copy can still have the one that was replaced, and the records say so.
//
// What wakes it is what it reads: the resources, the parts of their status below, and the AccessPolicies' loop, once it wrote policy-<org>. For
// all else, such as a Secret, it looks again every 30 s.
var Gateways engine.Loop = func(mgr ctrl.Manager, k *engine.Kit) error {
	g := &gateways{seen: map[string]time.Time{}, sent: map[string]time.Time{}, said: map[string]verdict{}, asked: map[string]*question{}, repairs: map[string]*repair{},
		documents: map[string]map[types.UID][]byte{}}
	return engine.For("gateways", g.run, engine.Called, &v1alpha1.Platform{}, &v1alpha1.AccessPolicy{},
		engine.Status{Object: &v1alpha1.Org{}, Reads: func(o client.Object) any { return o.(*v1alpha1.Org).Status.Scopes["identity"] }},
		engine.Status{Object: &v1alpha1.Agent{}, Reads: func(o client.Object) any { return o.(*v1alpha1.Agent).Status.IdentityClient }},
		engine.Status{Object: &v1alpha1.Model{}, Reads: func(o client.Object) any { return holds(o.(*v1alpha1.Model), "Available") }},
		engine.Status{Object: &v1alpha1.Tool{}, Reads: func(o client.Object) any {
			t := o.(*v1alpha1.Tool)
			return []any{usable(t), t.Status.Found}
		}})(mgr, k)
}

// mostKept is how many Orgs a configuration names in Kept. Each needs about 60 bytes in the gateway's record, up to four times: live and being
// deployed, in each part. The records of the Orgs above it are written at each deploy. A test makes it smaller.
var mostKept = 2000

// The loop's times. Tests make them shorter, in export_test.go.
var (
	now = time.Now
	// batchWindow is how long a change waits for others, from the first that the loop sees, so that they share a deploy.
	batchWindow = 30 * time.Second
	// removalGap is the least time between two deploys of a part. A change that takes a right away waits for nothing else, so without it one Org
	// could keep a gateway busy, and no deploy would ever be seen live.
	removalGap = 2 * time.Second
	// idleLooks is how often the loop looks while nothing is deployed, and deployLooks while something is. In the first firstLooks of a deploy
	// it looks every quickLooks: healthy copies have it within a second.
	idleLooks, deployLooks = 30 * time.Second, 10 * time.Second
	quickLooks, firstLooks = time.Second, 30 * time.Second
	// answerWait is how long a run waits for the copies to say what they have. If they take longer, the next run gets the answer, so that a copy
	// that doesn't answer never holds back a right that's taken away.
	answerWait = 500 * time.Millisecond
	// notLiveAfter is how long a deploy may take. After that, GatewaysDeployed is False.
	notLiveAfter = 15 * time.Minute
	// After a deploy that fails, or isn't live in time, the loop tries again after retryFirst, then twice as long each time, up to retryLast.
	retryFirst, retryLast = 30 * time.Second, 10 * time.Minute
	// soonAgain is the next look after a step that needs no wait, such as a change that was left out.
	soonAgain = time.Second
)

const (
	// askGateway is the longest call to a driver of a gateway or of identity.
	askGateway = 20 * time.Second
	// gatewayLabel is on each record, with the provider's name.
	gatewayLabel = "loopstrata.org/gateway"
	// recordKey is the key of a record in its ConfigMap, as in policy-<org>.
	recordKey = "record"
	// GatewaysDeployed is the Platform's condition that the loop judges.
	gatewaysDeployed = "GatewaysDeployed"
	// mostLive is the largest record of an Org at a gateway, in bytes. A ConfigMap holds 1 MiB. It's more than mostRecord, so that a policy that
	// was accepted fits.
	mostLive = 1<<20 - 32<<10
	// mostDeployed is how many configurations the record names as deployed. A copy with an older one counts as one that the loop doesn't know.
	mostDeployed = 10
)

var gatewayParts = []string{"models", "tools"}

// gateways is the loop. It remembers when it first saw a change, for the batch window. A new controller starts that window again. All its maps
// are by `<provider>/<part>`. Only `seen` and `sent` have times.
type gateways struct {
	mu    sync.Mutex
	seen  map[string]time.Time
	sent  map[string]time.Time // when the last deploy began
	said  map[string]verdict   // what the last look at a live configuration said
	asked map[string]*question // the question to the copies that's under way
	// documents is the text of each copy that the part's configuration uses, by the uid of its ConfigMap.
	documents map[string]map[types.UID][]byte
	// repairs is the tries to get live what's left, for a configuration that is.
	repairs map[string]*repair
}

// repair is a configuration that's live but for some Tools, Models or copies: the loop sends it again, later and later.
type repair struct {
	hash  string
	down  map[string]bool // each that was left since the last time that none was
	tries int
	next  time.Time
}

// question is one call of Live. It goes on when the run that began it ends. Once done is closed, live and err are the answer.
type question struct {
	hash string
	done chan struct{}
	stop context.CancelFunc
	live drivers.Live
	err  error
}

// tooSoon is how long a part's next deploy must still wait after its last one.
func (g *gateways) tooSoon(key string) time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	last, there := g.sent[key]
	if !there {
		return 0
	}
	return max(removalGap-now().Sub(last), 0)
}

func (g *gateways) first(key string) time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, there := g.seen[key]; !there {
		g.seen[key] = now()
	}
	return g.seen[key]
}

func (g *gateways) deploys(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sent[key] = now()
	delete(g.said, key)
	if q := g.asked[key]; q != nil { // its answer would be from before this deploy
		q.stop()
		delete(g.asked, key)
	}
}

// repairDue says which try to repair is due now, or 0. The first waits for retryFirst, since a new process needs a moment, and each other twice as long
// as the one before. A Tool, a Model or a copy that wasn't left before starts that again.
func (g *gateways) repairDue(key, hash string, down []drivers.Left) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.repairs[key]
	if s == nil || s.hash != hash {
		s = &repair{hash: hash, down: map[string]bool{}}
		g.repairs[key] = s
	}
	for _, t := range down {
		if !s.down[t.What] {
			s.down[t.What] = true
			s.tries, s.next = 0, now().Add(retryFirst)
		}
	}
	if now().Before(s.next) {
		return 0
	}
	s.tries++
	s.next = now().Add(retryAfter(s.tries))
	return s.tries
}

func (g *gateways) repaired(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.repairs, key)
}

func (g *gateways) says(key string, v verdict) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.said[key] = v
}

func (g *gateways) saidOf(key string) *verdict {
	g.mu.Lock()
	defer g.mu.Unlock()
	if v, there := g.said[key]; there {
		return &v
	}
	return nil
}

func (g *gateways) forget(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.seen, key)
}

func (g *gateways) documentsOf(key string) map[types.UID][]byte {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.documents[key]
}

// keepDocuments keeps only these, so that the memory holds no document that the part's configuration doesn't use.
func (g *gateways) keepDocuments(key string, used map[types.UID][]byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(used) == 0 {
		delete(g.documents, key)
		return
	}
	g.documents[key] = used
}

// --- the records ---

// orgRecord is `live-<org>--<provider>`: for one Org at one gateway, the rules that are live and those being deployed, in each part.
//
// Each part's rules name their policy record by its hash, and the record has each policy once. It keeps at most two: those that the parts
// deploy, and the newest that went live. While the two parts' live rules come from two policies, and a third is deployed, the older live
// one keeps only its hash. A part deploys only the policy that the other part deploys, or its own live one, so the parts deploy one at most.
type orgRecord struct {
	Format   int                        `json:"format"`
	OrgUID   types.UID                  `json:"orgUid"`
	Provider string                     `json:"provider"`
	Policies map[string]json.RawMessage `json:"policies,omitempty"` // by hash
	Newest   string                     `json:"newest,omitempty"`   // the hash of the policy that went live last
	Parts    map[string]*orgPart        `json:"parts,omitempty"`
}

type orgPart struct {
	Live      *orgRules `json:"live,omitempty"`
	Deploying *orgRules `json:"deploying,omitempty"`
	// Refused is a change of the Org's that makes a deploy fail, or that doesn't fit in this record. While its rules are the same, only what
	// they take away is deployed.
	Refused *refusal `json:"refused,omitempty"`
	// Suspect is a change that was in a deploy that failed, with others. The loop tries them one at a time.
	Suspect bool `json:"suspect,omitempty"`
	// Replaced is true if a copy can still have rules of the Org's that were taken away while their deploy was open.
	Replaced bool `json:"replaced,omitempty"`
}

func (p *orgPart) empty() bool {
	return p == nil || (p.Live == nil && p.Deploying == nil && p.Refused == nil && !p.Suspect && !p.Replaced)
}

// orgRules is the Org's rules in one configuration, and the hash of the policy record that they come from.
type orgRules struct {
	// Hash is of the configuration that first gave the Org these rules. A later one that has them too names the Org in its Kept.
	Hash   string `json:"hash"`
	Policy string `json:"policy,omitempty"` // a key of the record's policies
	// Rules is what the driver was given. Left is what it left out of them.
	Rules drivers.Rules `json:"rules"`
	Left  []left        `json:"left,omitempty"`
	// Down is each Tool and Model that the driver didn't leave out, but that doesn't go live: Live.Left. Nobody can use it. Only live rules have it.
	Down []left `json:"down,omitempty"`
	// Full is true if these are the Org's accepted rules, and not only what they take away.
	Full bool `json:"full,omitempty"`
}

// left is something that the driver left out, and why, as one of docs/CONTROLLER.md#the-reasons.
type left struct {
	What   string `json:"what"`
	Reason string `json:"reason"`
}

// leftOut is what the driver left out of an Org's own rules in a configuration. The driver's words can name what isn't the Org's, so only the
// log has them, once.
func (r *round) leftOut(p *orgPart, from drivers.Rendered, rules drivers.Rules) []left {
	org, own := rules.Org.Name, map[string]bool{"Org " + rules.Org.Name: true}
	for _, a := range rules.Agents {
		own["Agent "+org+"/"+a.Name] = true
		for _, m := range a.Models {
			own["Model "+m], own["Model "+org+"/"+m] = true, true // for each Org, or for this one only
		}
	}
	for _, t := range rules.Tools {
		own["Tool "+org+"/"+t.Name] = true
	}
	var out []left
	for _, l := range from.Left {
		if own[l.What] {
			out = append(out, left{l.What, l.Reason})
		}
	}
	slices.SortFunc(out, func(a, b left) int {
		return cmp.Or(strings.Compare(a.What, b.What), strings.Compare(a.Reason, b.Reason))
	})
	out = slices.Compact(out)
	if p.Live == nil || !slices.Equal(p.Live.Left, out) {
		for _, l := range from.Left {
			if own[l.What] {
				ctrl.LoggerFrom(r.ctx).Info("the gateway's driver left something out", "provider", r.provider, "part", r.part, "org", org,
					"what", l.What, "reason", l.Reason, "message", l.Message)
			}
		}
	}
	return out
}

// itemsIn is each Tool and each Org's Model that this configuration has, as the Orgs' records say, by `Tool <org>/<tool>` and
// `Model <org>/<model>`. What the driver left out isn't in it.
func (r *round) itemsIn(c config) map[string]bool {
	out := map[string]bool{}
	add := func(h *held) {
		p := h.rec.Parts[r.part]
		if p == nil {
			return
		}
		for _, given := range []*orgRules{p.Deploying, p.Live} {
			if !c.has(h.rec.OrgUID, given) {
				continue
			}
			org := given.Rules.Org.Name
			gone := func(what string) bool {
				return slices.ContainsFunc(given.Left, func(l left) bool { return l.What == what })
			}
			if gone("Org " + org) {
				return
			}
			for _, t := range given.Rules.Tools {
				if what := "Tool " + org + "/" + t.Name; !gone(what) {
					out[what] = true
				}
			}
			for _, a := range given.Rules.Agents {
				if gone("Agent " + org + "/" + a.Name) {
					continue
				}
				for _, m := range a.Models {
					if what := "Model " + org + "/" + m; !gone(what) && !gone("Model "+m) { // left out for this Org, or for each
						out[what] = true
					}
				}
			}
			return
		}
	}
	for _, m := range r.members {
		if !m.blocked {
			add(&m.held)
		}
	}
	for _, h := range r.leaving {
		add(h)
	}
	return out
}

// onlyItsOwn checks what the gateway says doesn't go live. It can name only Tools and Models of the configuration that was asked about. Anything
// else could be something that was taken away and is still there, so then the copies don't have the configuration. The text says so.
func (r *round) onlyItsOwn(l *drivers.Live, c config) string {
	if l.Has != "all" || len(l.Left) == 0 {
		l.Left = nil
		return ""
	}
	in := r.itemsIn(c)
	for _, x := range l.Left {
		if !in[x.What] {
			l.Has, l.Left = "some", nil
			return ". The gateway says that " + x.What + " isn't live, but this configuration doesn't have it. So it may still be there"
		}
	}
	return ""
}

// setDown puts what doesn't go live in the rules that are live, for each Org with this configuration. The driver's words go only to the log, once.
func (r *round) setDown(l drivers.Live, c config) {
	if l.Has != "all" {
		return // the driver didn't say
	}
	for _, m := range r.members {
		if m.blocked {
			continue
		}
		p := m.rec.Parts[r.part]
		if p == nil || !c.has(m.rec.OrgUID, p.Live) {
			continue
		}
		var down []left
		for _, x := range l.Left {
			if !strings.HasPrefix(x.What, "Tool "+m.org.Name+"/") && !strings.HasPrefix(x.What, "Model "+m.org.Name+"/") {
				continue
			}
			one := left{x.What, cmp.Or(x.Reason, "NotLive")}
			down = append(down, one)
			if !slices.Contains(p.Live.Down, one) {
				ctrl.LoggerFrom(r.ctx).Info("a Tool or a Model doesn't go live at the gateway, so nobody can use it", "provider", r.provider, "part", r.part,
					"org", m.org.Name, "what", one.What, "reason", one.Reason, "message", x.Message)
			}
		}
		slices.SortFunc(down, func(a, b left) int {
			return cmp.Or(strings.Compare(a.What, b.What), strings.Compare(a.Reason, b.Reason))
		})
		p.Live.Down = slices.CompactFunc(down, func(a, b left) bool { return a.What == b.What })
	}
}

// leftRoom is the most that an Org's `left` and `down` can need in its record, for these rules: an entry for each thing that can be left out. A Tool
// or a Model is in one of the two at most.
func leftRoom(rules drivers.Rules) int {
	const entry = 200 // two names of 63 characters, a reason and the JSON around them
	models := map[string]bool{}
	for _, a := range rules.Agents {
		for _, m := range a.Models {
			models[m] = true
		}
	}
	return entry * (1 + len(rules.Agents) + len(rules.Tools) + len(models))
}

type refusal struct {
	Inputs  string `json:"inputs"`           // the hash of the Org's rules that were refused
	Policy  string `json:"policy,omitempty"` // the hash of the policy record that they come from, for the AccessPolicy's Published
	Reason  string `json:"reason,omitempty"` // TooLarge if the loop refused them itself. Empty if the gateway did
	Message string `json:"message"`
}

func (f *refusal) verdict() verdict {
	return verdict{status.False, cmp.Or(f.Reason, "DeployFailed"), f.Message}
}

// gatewayRecord is `live--<provider>`. An Org's name can't be empty, so no Org's record has this name.
type gatewayRecord struct {
	Format   int                     `json:"format"`
	Provider string                  `json:"provider"`
	Parts    map[string]*gatewayPart `json:"parts,omitempty"`
}

type gatewayPart struct {
	// Target is where the part's configuration went: the provider's driver and settings at the last deploy. If they change, the loop takes
	// the rights away there first, with these.
	Target    *target     `json:"target,omitempty"`
	Live      *liveConfig `json:"live,omitempty"`
	Deploying *deploying  `json:"deploying,omitempty"`
	// Replaced is true from when a deploy is given up that a copy can have, until a later one is live. Meanwhile Live isn't what each copy has.
	Replaced bool `json:"replaced,omitempty"`
	// Deployed is the hash of each of the last configurations that the loop deployed, the newest first. A copy that has one of them is only behind.
	Deployed []string  `json:"deployed,omitempty"`
	Attempts int       `json:"attempts,omitempty"`
	Next     time.Time `json:"next,omitzero"` // when to try again
	// Failed is why the last deploy failed, when no Org's change was the cause. Until Next, the same input isn't deployed again.
	Failed *failure `json:"failed,omitempty"`
}

// target is a provider's driver and the settings that find its gateway. The audience isn't one of them: it changes only what's rendered.
type target struct {
	Driver     string         `json:"driver"`
	URL        string         `json:"url,omitempty"`
	Credential string         `json:"credential,omitempty"` // the Secret's name, never its value
	Config     map[string]any `json:"config,omitempty"`     // with the driver's defaults
}

func targetOf(p v1alpha1.Provider) target {
	t := target{Driver: p.Driver, URL: p.URL, Config: p.Config}
	if p.Credential != nil {
		t.Credential = p.Credential.Name
	}
	if s := catalogue.Drivers().Drivers[p.Driver].Config; s != nil {
		given := p.Config
		if given == nil {
			given = map[string]any{}
		}
		t.Config, _ = s.WithDefaults(given).(map[string]any)
	}
	return t
}

func (t target) same(other target) bool { return hashOf(t) == hashOf(other) }

// onto is the provider p, with the driver and settings of t.
func (t target) onto(p v1alpha1.Provider) v1alpha1.Provider {
	p.Driver, p.URL, p.Config, p.Credential = t.Driver, t.URL, t.Config, nil
	if t.Credential != "" {
		p.Credential = &v1alpha1.Secret{Name: t.Credential}
	}
	return p
}

// deploys notes that a configuration is deployed.
func (p *gatewayPart) deploys(hash string) {
	before := slices.DeleteFunc(p.Deployed, func(h string) bool { return h == hash })
	p.Deployed = append([]string{hash}, before[:min(len(before), mostDeployed-1)]...)
}

// serves says whether the gateway can have a configuration of ours.
func (p *gatewayPart) serves() bool {
	return p != nil && (p.Live != nil || p.Deploying != nil || p.Replaced)
}

// config is one configuration of a part, and which Orgs' rules are in it.
type config struct {
	Hash string `json:"hash"`
	// Kept is each Org whose rules this configuration has as they were, by its uid, with the Hash in the Org's record. That record isn't written
	// for this configuration. So a change of one Org writes no other Org's record.
	Kept map[types.UID]string `json:"kept,omitempty"`
}

// has says whether these rules, from the record of the Org with this uid, are in the configuration. What nothing names isn't in it.
func (c config) has(org types.UID, rules *orgRules) bool {
	if rules == nil || rules.Hash == "" {
		return false
	}
	return rules.Hash == c.Hash || rules.Hash == c.Kept[org]
}

type liveConfig struct {
	config
	Guess bool `json:"guess,omitempty"` // the driver couldn't tell, and the wait was over
	// Models is the uid and a hash of each Model in it, by name. So the loop sees that one is taken away. The Orgs' records have the rest.
	Models map[string]string `json:"models,omitempty"`
}

type deploying struct {
	config
	Since  time.Time         `json:"since"`
	Trying string            `json:"trying,omitempty"` // the suspect whose change is in it
	Sent   bool              `json:"sent,omitempty"`   // Deploy took it. If not, it's sent again
	Models map[string]string `json:"models,omitempty"` // as in liveConfig
}

type failure struct {
	Input   string `json:"input"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

func orgRecordName(org, provider string) string { return "live-" + org + "--" + provider }
func gatewayRecordName(provider string) string  { return "live--" + provider }

// keep writes a record if it changed: a new ConfigMap, or the version that was read. It gives the ConfigMap as it is then.
func keep(ctx context.Context, k *engine.Kit, cm *corev1.ConfigMap, name string, labels map[string]string, record any) (*corev1.ConfigMap, error) {
	return keepIn(ctx, k, k.Namespace, cm, name, labels, record)
}

// keepIn is keep, in another namespace than the controller's own.
func keepIn(ctx context.Context, k *engine.Kit, namespace string, cm *corev1.ConfigMap, name string, labels map[string]string, record any) (*corev1.ConfigMap, error) {
	b, err := json.Marshal(record)
	if err != nil {
		return cm, err
	}
	if cm != nil && cm.Data[recordKey] == string(b) {
		return cm, nil
	}
	if cm == nil {
		cm = &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels}, Data: map[string]string{recordKey: string(b)}}
		if err := k.Create(ctx, cm); err != nil {
			return nil, err
		}
		return cm, nil
	}
	cm = cm.DeepCopy()
	cm.Data = map[string]string{recordKey: string(b)}
	if err := k.Update(ctx, cm); err != nil {
		return nil, err
	}
	return cm, nil
}

func read(cm *corev1.ConfigMap, into any) bool {
	return cm != nil && json.Unmarshal([]byte(cm.Data[recordKey]), into) == nil
}

// hashOf is a short hash of a value's JSON, whose maps are in order.
func hashOf(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // a bug: these types are JSON
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// --- one run ---

// verdict is what one gateway says of GatewaysDeployed.
type verdict struct{ status, reason, message string }

func (g *gateways) run(ctx context.Context, k *engine.Kit, p *v1alpha1.Platform) (time.Duration, error) {
	if p.Name != "default" {
		return 0, nil // the Platform's loop says that it's no Platform of ours
	}
	if p.Status.ObservedGeneration != p.Generation {
		return time.Second, nil // the Platform's loop goes first: the providers' states are for an older spec
	}
	// The loop writes GatewaysDeployed only. The other conditions are the Platform's loop's, and stay as they are.
	judged := engine.Judged{}
	for _, c := range p.Status.Conditions {
		if c.Type != gatewaysDeployed && c.Type != status.Ready {
			judged[c.Type] = status.Judged{Status: c.Status, Reason: c.Reason, Message: c.Message}
		}
	}
	found, err := k.Check(ctx, p)
	if err != nil {
		return 0, err
	}
	if f, there := found[status.Ready]; there {
		judged[status.Ready] = f
	} else {
		judged.True(status.Ready)
	}

	orgs := &v1alpha1.OrgList{}
	if err := k.List(ctx, orgs); err != nil {
		return 0, err
	}
	all, err := gatewaysOf(ctx, k, p, orgs.Items)
	if err != nil {
		return 0, err
	}
	again, said := idleLooks, []verdict(nil)
	for _, gw := range all {
		v, after, err := g.one(ctx, k, p, gw)
		if err != nil {
			return 0, err
		}
		if v.message != "" {
			v.message = "provider " + gw.provider + ", part " + gw.part + ": " + v.message
		}
		said, again = append(said, v), min(again, after)
	}
	if f, there := found[gatewaysDeployed]; there {
		judged[gatewaysDeployed] = f
	} else {
		judged[gatewaysDeployed] = sum(said)
	}
	return max(again, 10*time.Millisecond), k.WriteStatus(ctx, p, p, judged) // 0 would be never
}

// sum is the gateways' verdicts in one: False before Unknown before True.
func sum(said []verdict) status.Judged {
	out := status.Judged{Status: status.True, Reason: gatewaysDeployed}
	var messages []string
	for _, rank := range []string{status.False, status.Unknown, status.True} {
		for _, v := range said {
			if v.status != rank {
				continue
			}
			if len(messages) == 0 {
				out = status.Judged{Status: v.status, Reason: v.reason}
			}
			if v.message != "" {
				messages = append(messages, v.message)
			}
		}
		if len(messages) > 0 || out.Status != status.True {
			break
		}
	}
	out.Message = strings.Join(messages, "; ")
	return out
}

// gateway is one provider for one part, and the Orgs that use it.
type gateway struct {
	provider, part string
	orgs           []*v1alpha1.Org // by name
	// kept is a gateway whose record has a configuration that's live or being deployed. Its rights stay there until the loop deploys again.
	kept bool
	// target is where the last deploy went, as the record has it. Nil in a record from before targets.
	target *target
}

// gatewayFor is the provider that an Org uses for a gateway's part: its own, or else the Platform's. Empty if there's none. Without an Org,
// it's the Platform's.
func gatewayFor(p *v1alpha1.Platform, o *v1alpha1.Org, part string) string {
	var own v1alpha1.OrgUse
	if o != nil {
		own = or(o.Spec.Use)
	}
	return map[string]string{"models": cmp.Or(own.Models, p.Spec.Use.Models), "tools": cmp.Or(own.Tools, p.Spec.Use.Tools)}[part]
}

// gatewaysOf is each gateway: the Platform's for each part, each that an Org uses instead, and each that still has a configuration from before.
func gatewaysOf(ctx context.Context, k *engine.Kit, p *v1alpha1.Platform, orgs []v1alpha1.Org) ([]gateway, error) {
	found := map[[2]string]*gateway{}
	add := func(provider, part string) *gateway {
		key := [2]string{provider, part}
		if found[key] == nil {
			found[key] = &gateway{provider: provider, part: part}
		}
		return found[key]
	}
	for _, part := range gatewayParts {
		if base := gatewayFor(p, nil, part); base != "" {
			add(base, part)
		}
		for i := range orgs {
			o := &orgs[i]
			if name := gatewayFor(p, o, part); name != "" && o.DeletionTimestamp.IsZero() {
				g := add(name, part)
				g.orgs = append(g.orgs, o)
			}
		}
	}
	records := &corev1.ConfigMapList{}
	if err := k.Live.List(ctx, records, client.InNamespace(k.Namespace), client.HasLabels{gatewayLabel}); err != nil {
		return nil, err
	}
	for _, cm := range records.Items {
		var r gatewayRecord
		if provider := cm.Labels[gatewayLabel]; cm.Name == gatewayRecordName(provider) && read(&cm, &r) && r.Format == 1 && r.Provider == provider {
			for part, state := range r.Parts {
				if slices.Contains(gatewayParts, part) && state.serves() {
					g := add(provider, part)
					g.kept, g.target = true, state.Target
				}
			}
		}
	}
	var out []gateway
	for _, key := range slices.SortedFunc(maps.Keys(found), func(a, b [2]string) int { return cmp.Or(strings.Compare(a[0], b[0]), strings.Compare(a[1], b[1])) }) {
		g := found[key]
		slices.SortFunc(g.orgs, func(a, b *v1alpha1.Org) int { return strings.Compare(a.Name, b.Name) })
		out = append(out, *g)
	}
	return out, nil
}

// one takes the next step for one gateway.
func (g *gateways) one(ctx context.Context, k *engine.Kit, p *v1alpha1.Platform, gw gateway) (verdict, time.Duration, error) {
	about, there := p.Spec.Providers[gw.provider]
	// A gateway that the loop can't reach keeps the configuration that it has, with its rights. The loop can't take them away: it says so,
	// and never says True.
	stuck := func(v verdict) (verdict, time.Duration, error) {
		if gw.kept {
			v.message += ". Its last configuration can still be live, with its rights. "
			if there {
				v.message += "Correct this until a configuration without them is live"
			} else {
				v.message += "Put the provider back until a configuration without them is live"
			}
		}
		return v, idleLooks, nil
	}
	d, isGateway := k.Drivers[about.Driver].(drivers.Gateway)
	to := targetOf(about)
	// A part whose provider has another driver or other settings keeps its configuration where the last deploy put it. The loop takes its
	// rights away there first, with the driver and settings of that deploy. No Org gets rights there, or at the new place until then.
	retiring := there && gw.kept && gw.target != nil && !gw.target.same(to)
	if retiring {
		old, ok := k.Drivers[gw.target.Driver].(drivers.Gateway)
		if !ok {
			return stuck(verdict{status.False, "WrongPart", "this program has no gateway driver " + gw.target.Driver + ", which made the last configuration"})
		}
		d, to = old, *gw.target
	} else if there && k.Drivers[about.Driver] != nil && !isGateway {
		return stuck(verdict{status.False, "WrongPart", "this program's driver " + about.Driver + " can't deploy a gateway"})
	}
	platform := p
	if retiring {
		changed := *p
		changed.Spec.Providers = maps.Clone(p.Spec.Providers)
		changed.Spec.Providers[gw.provider] = to.onto(about)
		platform = &changed
	}
	provider, err := k.Provider(ctx, platform, gw.provider)
	if e, ours := errors.AsType[*drivers.Error](err); ours {
		return stuck(verdict{status.False, e.Reason, e.Message})
	} else if err != nil {
		return verdict{}, 0, err
	}
	// The Platform's loop asks the provider with its present driver and settings. While the loop retires a gateway, that answer is about
	// another place.
	if known, err := answers(p, gw.provider); !retiring && !known {
		return verdict{status.Unknown, "NotChecked", "the Platform's loop hasn't asked the provider yet"}, deployLooks, nil
	} else if !retiring && err != nil {
		e, _ := errors.AsType[*drivers.Error](err)
		return verdict{status.False, e.Reason, e.Message}, idleLooks, nil
	}

	orgs := gw.orgs
	if retiring {
		orgs = nil // each Org's record is one that leaves
	}
	r := &round{ctx: ctx, k: k, g: g, platform: platform, provider: gw.provider, part: gw.part, driver: d, target: to, p: provider, unsupported: map[string]string{}}
	if err := r.load(orgs); err != nil {
		return verdict{}, 0, err
	}
	if !retiring {
		return r.step()
	}
	v, after, err := r.step()
	text := "the driver " + to.Driver + " takes the rights away from the last configuration, with the settings of the last deploy"
	if v.message != "" {
		text += ": " + v.message
	}
	switch {
	case len(gw.orgs) == 0:
		v.message = text
	case k.Drivers[about.Driver] == nil:
		v = verdict{status.False, "DriverNotFound", "this program has no driver " + about.Driver + ". Meanwhile " + text}
	case !isGateway:
		v = verdict{status.False, "WrongPart", "this program's driver " + about.Driver + " can't deploy a gateway. Meanwhile " + text}
	default:
		// The Orgs get their rights at the new place only after this, so the gateway isn't deployed yet.
		if v.status == status.True {
			v.status, v.reason = status.Unknown, "Deploying"
		}
		v.message = "the provider's driver or settings changed. Its Orgs get rights at the new place after " + text
	}
	return v, after, err
}

// step takes the next step for one gateway, from its records.
func (r *round) step() (verdict, time.Duration, error) {
	state := r.gw.Parts[r.part]
	if len(r.members) == 0 && len(r.leaving) == 0 && !state.serves() {
		return verdict{status.True, gatewaysDeployed, ""}, idleLooks, nil // nobody uses it, and it has nothing of ours
	}
	for _, m := range r.members {
		if !m.blocked {
			if err := r.accept(m); err != nil {
				return verdict{}, 0, err
			}
		}
	}
	var v verdict
	var after time.Duration
	var err error
	if state != nil && state.Deploying != nil {
		v, after, err = r.underWay()
	} else {
		v, after, err = r.idle()
	}
	// An Org whose identity driver can't say how the gateway knows its tokens gets no rights here. The words name the provider, never an Org.
	for _, name := range slices.Sorted(maps.Keys(r.unsupported)) {
		note := "the Orgs that use the identity provider " + name + " get no rights here: its driver " + r.unsupported[name] +
			" can't say how a gateway knows their tokens (NotSupported)"
		v.message = strings.TrimPrefix(v.message+"; "+note, "; ")
	}
	return v, after, err
}

// round is one step at one gateway.
type round struct {
	ctx            context.Context
	k              *engine.Kit
	g              *gateways
	platform       *v1alpha1.Platform
	provider, part string
	driver         drivers.Gateway
	target         target // where it deploys: the provider's, or the last deploy's while it retires a gateway
	p              drivers.Provider

	gwCM    *corev1.ConfigMap
	gw      *gatewayRecord
	members []*member         // the Orgs that use it, by name
	leaving []*held           // the records of Orgs that don't use it any more, or are gone
	trying  string            // the suspect whose change is in this deploy
	input   string            // the hash of what the driver was given
	models  map[string]string // a hash of each Model that it was given, by name
	// unsupported is each identity provider whose driver has no Token, with that driver. Its Orgs get no rights.
	unsupported map[string]string
}

// held is an Org's record, as Live read it.
type held struct {
	cm  *corev1.ConfigMap // nil if there's none yet
	rec *orgRecord
}

func (h *held) part(name string) *orgPart {
	if h.rec.Parts == nil {
		h.rec.Parts = map[string]*orgPart{}
	}
	if h.rec.Parts[name] == nil {
		h.rec.Parts[name] = &orgPart{}
	}
	return h.rec.Parts[name]
}

// tidy removes the parts that hold nothing, and the policies that no part names. Of more than two policies, it keeps only those that a part
// deploys and the newest that went live: see orgRecord.
func (h *held) tidy() {
	for name, p := range h.rec.Parts {
		if p.empty() {
			delete(h.rec.Parts, name)
		}
	}
	named, deployed := map[string]bool{}, map[string]bool{}
	for _, p := range h.rec.Parts {
		if p.Live != nil && p.Live.Policy != "" {
			named[p.Live.Policy] = true
		}
		if d := p.Deploying; d != nil && d.Policy != "" {
			named[d.Policy] = true
			if p.Live == nil || p.Live.Policy != d.Policy {
				deployed[d.Policy] = true
			}
		}
	}
	if !named[h.rec.Newest] {
		h.rec.Newest = ""
	}
	for hash := range h.rec.Policies {
		if !named[hash] || (len(named) > 2 && !deployed[hash] && hash != h.rec.Newest) {
			delete(h.rec.Policies, hash)
		}
	}
	if len(h.rec.Policies) == 0 {
		h.rec.Policies = nil
	}
}

// wentLive is for a part whose rules went live: their policy is the newest that went live, if the record has it.
func (h *held) wentLive(p *orgPart) {
	if ref := p.Live.Policy; ref != "" && h.rec.Policies[ref] != nil {
		h.rec.Newest = ref
	}
}

// member is an Org that uses the gateway.
type member struct {
	held
	org *v1alpha1.Org
	// blocked is an Org whose record's name has another owner, such as an earlier Org of that name. Nothing of it is rendered until that
	// record is gone, after a deploy without the earlier Org is live.
	blocked    bool
	full       drivers.Rules   // its accepted rules
	policy     json.RawMessage // the policy record that they come from
	policyHash string          // its hash
	chosen     *orgRules       // what this deploy gives it
}

func (r *round) key() string { return r.provider + "/" + r.part }

func (r *round) state() *gatewayPart {
	if r.gw.Parts == nil {
		r.gw.Parts = map[string]*gatewayPart{}
	}
	if r.gw.Parts[r.part] == nil {
		r.gw.Parts[r.part] = &gatewayPart{}
	}
	return r.gw.Parts[r.part]
}

// load reads the records. One with another owner mark, or none, is neither used nor changed.
func (r *round) load(orgs []*v1alpha1.Org) error {
	r.gw = &gatewayRecord{Format: 1, Provider: r.provider}
	cm := &corev1.ConfigMap{}
	switch err := r.k.Live.Get(r.ctx, types.NamespacedName{Namespace: r.k.Namespace, Name: gatewayRecordName(r.provider)}, cm); {
	case apierrors.IsNotFound(err):
	case err != nil:
		return err
	default:
		r.gwCM = cm
		var found gatewayRecord
		if read(cm, &found) && found.Format == 1 && found.Provider == r.provider {
			r.gw = &found
		}
	}

	list := &corev1.ConfigMapList{}
	if err := r.k.Live.List(r.ctx, list, client.InNamespace(r.k.Namespace), client.MatchingLabels{gatewayLabel: r.provider}); err != nil {
		return err
	}
	byName := map[string]*corev1.ConfigMap{}
	for i := range list.Items {
		if c := &list.Items[i]; c.Name != gatewayRecordName(r.provider) {
			byName[c.Name] = c
		}
	}
	ours := func(c *corev1.ConfigMap) *orgRecord {
		var found orgRecord
		owner := types.UID(c.Labels[engine.OwnerLabel])
		if owner == "" || !read(c, &found) || found.Format != 1 || found.OrgUID != owner || found.Provider != r.provider {
			return nil
		}
		return &found
	}
	for _, o := range orgs {
		m := &member{org: o}
		name := orgRecordName(o.Name, r.provider)
		if c := byName[name]; c != nil {
			if engine.Ours(c, o.UID, "ConfigMap "+name) != nil {
				m.blocked = true
			} else {
				delete(byName, name)
				m.cm = c
				if found := ours(c); found != nil {
					m.rec = found
				}
			}
		}
		if m.rec == nil {
			m.rec = &orgRecord{Format: 1, OrgUID: o.UID, Provider: r.provider}
		}
		r.members = append(r.members, m)
	}
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		if found := ours(byName[name]); found != nil {
			r.leaving = append(r.leaving, &held{cm: byName[name], rec: found})
		}
	}
	return nil
}

// --- what was accepted ---

// accept finds the Org's accepted rules. Whatever is missing or not its own gives no rights: never more than was accepted.
func (r *round) accept(m *member) error {
	o := m.org
	m.full = drivers.Rules{Org: drivers.Org{Name: o.Name, UID: o.UID}}
	token, ok, err := r.token(m)
	if err != nil || !ok {
		return err
	}
	m.full.Token = token

	cm, accepted, err := policyOf(r.ctx, r.k, o)
	if _, notOurs := errors.AsType[*drivers.Error](err); err != nil && !notOurs {
		return err
	}
	if accepted == nil {
		return nil
	}
	m.policy, m.policyHash = json.RawMessage(cm.Data[recordKey]), policyRef(cm)

	agents, tools := &v1alpha1.AgentList{}, &v1alpha1.ToolList{}
	if err := errors.Join(r.k.List(r.ctx, agents, client.InNamespace(o.Name)), r.k.List(r.ctx, tools, client.InNamespace(o.Name))); err != nil {
		return err
	}
	tools.Items = staying(tools.Items)
	apis, err := apisOf(r.ctx, r.k, o.Name, tools.Items)
	if err != nil {
		return err
	}
	m.full = r.rules(m, accepted, agents.Items, tools.Items, apis)
	return nil
}

// usable says whether a Tool's operations count: its document or MCP server has them all, or had them all when it was last read, and can't be read now. The
// gateway then goes on with what was checked and approved, so a fault of the reader or of the document's server stops no call. If the
// last read found only some, the Tool was taken away, and a fault after that doesn't bring it back. docs/CONTROLLER.md#tool.
func usable(t *v1alpha1.Tool) bool {
	return holds(t, "OperationsFound") || t.Status.ObservedGeneration == t.Generation && len(t.Status.Found) == len(t.Spec.Operations) &&
		slices.ContainsFunc(t.Status.Conditions, func(c status.Condition) bool {
			return c.Type == "OperationsFound" && c.ObservedGeneration == t.Generation && (c.Reason == "NoAnswer" || c.Reason == "NoPlatform")
		})
}

// rules is what the accepted policy gives with these Tools and Agents.
func (r *round) rules(m *member, accepted *policyRecord, agents []v1alpha1.Agent, tools []v1alpha1.Tool, apis map[types.UID]drivers.API) drivers.Rules {
	out := drivers.Rules{Org: m.full.Org, Token: m.full.Token}
	// An operation counts only if it was found, and is as it was accepted. Nobody gets another, and the Tool goes without it.
	counts, effects := accepted.effects(tools, apis, nil), map[string]string{}
	for _, t := range tools {
		if addressOf(&t) == "" || !usable(&t) {
			continue
		}
		rendered := asRendered(&t, slices.DeleteFunc(slices.Clone(t.Status.Found), func(op string) bool { return counts[t.Name+"."+op] == "" }), apis[t.UID])
		for op := range rendered.Operations {
			effects[t.Name+"."+op] = counts[t.Name+"."+op]
		}
		if r.part == "tools" && len(rendered.Operations) > 0 {
			out.Tools = append(out.Tools, rendered)
		}
	}
	granted, _ := accepted.Spec["agents"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(accepted.Agents)) {
		i := slices.IndexFunc(agents, func(a v1alpha1.Agent) bool { return a.Name == name })
		if _, named := granted[name]; !named || i < 0 || agents[i].UID != accepted.Agents[name] || agents[i].Status.IdentityClient == "" || !agents[i].DeletionTimestamp.IsZero() {
			continue
		}
		a := agents[i]
		rights := accepted.rightsOf(name, effects)
		given := drivers.Rights{Name: name, UID: a.UID, Client: a.Status.IdentityClient}
		if r.part == "models" {
			given.Models, given.Limits = rights.Models, agentLimits(granted[name], or(m.org.Spec.Limits).PerUser)
		} else {
			given.Operations = rights.Tools
		}
		out.Agents = append(out.Agents, given)
	}
	if roles, _ := accepted.Spec["roles"].(map[string]any); r.part == "tools" && len(roles) > 0 {
		out.Roles = map[string][]string{}
		for op, names := range roles {
			list, _ := names.([]any)
			for _, n := range list {
				if s, ok := n.(string); ok {
					out.Roles[op] = append(out.Roles[op], s)
				}
			}
		}
	}
	if r.part == "models" {
		out.TokensPerDay = int(or(m.org.Spec.Limits).ModelTokensPerDay)
	}
	out.Needs = checks.Needs(accepted.Spec, limitsOf(m.org))
	return normal(out)
}

// agentLimits is the limits in an agent's grant. The Org's `perUser` counts only where the grant has none.
func agentLimits(grant any, perUser *v1alpha1.Rate) drivers.Limits {
	g, _ := grant.(map[string]any)
	budget, _ := g["budget"].(map[string]any)
	out := drivers.Limits{TokensPerDay: checks.Whole(budget["modelTokensPerDay"])}
	if own, given := g["perUser"].(map[string]any); given {
		out.UserRequestsPerMinute, out.UserTokensPerDay = checks.Whole(own["requestsPerMinute"]), checks.Whole(own["modelTokensPerDay"])
	} else if perUser != nil {
		out.UserRequestsPerMinute, out.UserTokensPerDay = int(perUser.RequestsPerMinute), int(perUser.ModelTokensPerDay)
	}
	return out
}

// lower is the stricter of two limits, where 0 is none.
func lower(a, b int) int {
	if a == 0 || b == 0 {
		return max(a, b)
	}
	return min(a, b)
}

// limitsOf is the Org's limits, as their JSON has them: a field that's set is a key.
func limitsOf(o *v1alpha1.Org) map[string]any {
	limits, l := map[string]any{}, or(o.Spec.Limits)
	for field, set := range map[string]bool{"perUser": l.PerUser != nil, "modelTokensPerDay": l.ModelTokensPerDay != 0, "costPerMonth": l.CostPerMonth != 0, "warnAt": l.WarnAt != 0} {
		if set {
			limits[field] = true
		}
	}
	return limits
}

// asRendered is a Tool with an openapi or mcp backend as a gateway's configuration has it, with those of its operations that were found, and where their
// calls go. `api` is what its present copy says: an mcp backend has none.
func asRendered(t *v1alpha1.Tool, operations []string, api drivers.API) drivers.Tool {
	out := drivers.Tool{Name: t.Name, UID: t.UID, Backend: backendOf(t), URL: addressOf(t), ActsAs: actsAsOf(t), Credential: keyNamedBy(t) != nil, Operations: map[string]string{},
		Description: t.Spec.Description}
	for _, op := range operations {
		if spec, there := t.Spec.Operations[op]; there {
			out.Operations[op] = cmp.Or(spec.BackendName, op)
			if spec.Description != nil && *spec.Description != "" {
				if out.Descriptions == nil {
					out.Descriptions = map[string]string{}
				}
				out.Descriptions[op] = *spec.Description
			}
		}
	}
	return withCalls(out, &api)
}

// withCalls is the Tool with the calls that `api` has for its operations, and no others.
func withCalls(t drivers.Tool, api *drivers.API) drivers.Tool {
	t.API = nil
	if api == nil || api.Hash == "" {
		return t
	}
	t.API = &drivers.API{Hash: api.Hash, Server: api.Server, Calls: map[string]drivers.Call{}}
	for _, backend := range t.Operations {
		if call, there := api.Calls[backend]; there {
			t.API.Calls[backend] = call
		}
	}
	return t
}

// callOf is where a call of one operation goes. It's empty for a Tool without an API.
func callOf(t *drivers.Tool, backend string) (server string, call drivers.Call) {
	if t.API == nil {
		return "", drivers.Call{}
	}
	return t.API.Server, t.API.Calls[backend]
}

// withDocuments gives the driver the document of each Tool that has an API. If a copy isn't there any more, nobody gets that Tool until its
// document is read again. The others don't wait for it.
//
// It lists the copies each time, without their data, to see which are there. It reads the data only once: a copy never changes.
func (r *round) withDocuments() (map[string][]byte, error) {
	var out map[string][]byte
	var there map[string]metav1.PartialObjectMetadata
	read, used := r.g.documentsOf(r.key()), map[types.UID][]byte{}
	for _, m := range r.members {
		if m.chosen == nil || nothing(m.chosen.Rules) {
			continue
		}
		var lost []string
		for _, t := range m.chosen.Rules.Tools {
			if t.API == nil {
				continue
			}
			if there == nil {
				copies, err := copiesOf(r.ctx, r.k)
				if err != nil {
					return nil, err
				}
				there = make(map[string]metav1.PartialObjectMetadata, len(copies))
				for _, c := range copies {
					there[c.Name] = c
				}
			}
			c, found := there[copyName(t.UID, t.API.Hash)]
			document := read[c.UID]
			if found && document == nil {
				var err error
				if document, err = documentOf(r.ctx, r.k, &c, t.API.Hash); err != nil {
					return nil, err
				}
			}
			if document == nil {
				lost = append(lost, t.Name)
				continue
			}
			used[c.UID] = document
			if out == nil {
				out = map[string][]byte{}
			}
			out[t.API.Hash] = document
		}
		if len(lost) > 0 {
			given := *m.chosen
			given.Rules, given.Full = without(given.Rules, lost), false
			m.chosen = &given
		}
	}
	r.g.keepDocuments(r.key(), used)
	return out, nil
}

// without is an Org's rules without some of its Tools.
func without(in drivers.Rules, tools []string) drivers.Rules {
	in.Tools = slices.DeleteFunc(slices.Clone(in.Tools), func(t drivers.Tool) bool { return slices.Contains(tools, t.Name) })
	in.Agents = slices.Clone(in.Agents)
	for i, a := range in.Agents {
		in.Agents[i].Operations = slices.DeleteFunc(slices.Clone(a.Operations), func(op string) bool {
			tool, _, _ := strings.Cut(op, ".")
			return slices.Contains(tools, tool)
		})
	}
	return normal(in)
}

// token is how the gateway knows the Org's tokens, from its identity driver. While that gives no answer, the token that's live stays. Without
// one, the Org gets no rights.
func (r *round) token(m *member) (drivers.Token, bool, error) {
	o := m.org
	name := cmp.Or(or(o.Spec.Use).Identity, r.platform.Spec.Use.Identity)
	driver := r.platform.Spec.Providers[name].Driver
	d, ok := r.k.Drivers[driver].(drivers.Tokens)
	if !ok && r.k.Drivers[driver] != nil {
		r.unsupported[name] = driver
	}
	place := o.Status.Scopes["identity"]
	if !ok || place == "" {
		return drivers.Token{}, false, nil // NotSupported, or the Org has no place yet
	}
	stays := func(err error) (drivers.Token, bool, error) {
		if e, _ := errors.AsType[*drivers.Error](err); e != nil && e.Again {
			// First the deploy that's under way: another token than its own would look like a right that's taken away.
			for _, had := range []*orgRules{m.part(r.part).Deploying, m.part(r.part).Live} {
				if had != nil && had.Rules.Token != (drivers.Token{}) {
					return had.Rules.Token, true, nil
				}
			}
		}
		return drivers.Token{}, false, nil
	}
	p, err := r.k.Provider(r.ctx, r.platform, name)
	if _, known := errors.AsType[*drivers.Error](err); err != nil && !known {
		return drivers.Token{}, false, err
	} else if err != nil {
		return stays(err)
	}
	var t drivers.Token
	if err := engine.Ask(r.ctx, askGateway, "find out which tokens the gateway accepts from the Org "+o.Name, func(context.Context) (err error) {
		t, err = d.Token(p, drivers.Org{Name: o.Name, UID: o.UID}, place, checks.Audience(r.provider, r.platform.Spec.Providers[r.provider].Audience, r.part))
		return err
	}); err != nil {
		return stays(err)
	}
	if r.sharesAudience() && !slices.ContainsFunc([]*orgRules{m.part(r.part).Deploying, m.part(r.part).Live}, func(had *orgRules) bool {
		return had != nil && had.Rules.Token.Audience == t.Audience
	}) {
		return drivers.Token{}, false, nil
	}
	return t, true, nil
}

// sharesAudience says whether another provider of the Platform gets this gateway's audience too. A token for one would then work at the other. The
// Platform's `ConfigValid` says so. Meanwhile only an Org whose rules are here with this audience already gets rights here, as its policy says.
func (r *round) sharesAudience() bool {
	all := r.platform.Spec.Providers
	mine := checks.Audience(r.provider, all[r.provider].Audience, r.part)
	for name, p := range all {
		if name != r.provider && slices.Contains(checks.Audiences(name, p.Audience, catalogue.Drivers().Drivers[p.Driver]), mine) {
			return true
		}
	}
	return false
}

// holds says whether a condition is True, for the resource's present spec.
func holds(o v1alpha1.Object, condition string) bool {
	if o.Head().ObservedGeneration != o.GetGeneration() {
		return false
	}
	for _, c := range o.Head().Conditions {
		if c.Type == condition {
			return c.Status == status.True && c.ObservedGeneration == o.GetGeneration()
		}
	}
	return false
}

func hostOf(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// normal puts everything in order, and leaves out what's empty: the same rules give the same JSON, and the same configuration.
func normal(in drivers.Rules) drivers.Rules {
	sorted := func(s []string) []string {
		if len(s) == 0 {
			return nil
		}
		return slices.Compact(slices.Sorted(slices.Values(s)))
	}
	out := drivers.Rules{Org: in.Org, Token: in.Token, Needs: sorted(in.Needs), TokensPerDay: in.TokensPerDay}
	for _, a := range in.Agents {
		a.Models, a.Operations = sorted(a.Models), sorted(a.Operations)
		out.Agents = append(out.Agents, a)
	}
	slices.SortFunc(out.Agents, func(a, b drivers.Rights) int { return strings.Compare(a.Name, b.Name) })
	for op, roles := range in.Roles {
		if roles = sorted(roles); roles != nil {
			if out.Roles == nil {
				out.Roles = map[string][]string{}
			}
			out.Roles[op] = roles
		}
	}
	for _, t := range in.Tools {
		if len(t.Operations) == 0 {
			t.Operations = nil
		}
		out.Tools = append(out.Tools, t)
	}
	slices.SortFunc(out.Tools, func(a, b drivers.Tool) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// nothing is rules that give no rights: without a token, the Org isn't in the configuration at all.
func nothing(r drivers.Rules) bool { return r.Token == (drivers.Token{}) }

// removals is what's live of an Org's rules, less what its new rules take away. It gives nothing that's new.
func removals(live *orgRules, full drivers.Rules) drivers.Rules {
	out := drivers.Rules{Org: full.Org}
	// Another token, such as from another realm, takes the live one's trust away: the Org is left out until its change goes in.
	if live == nil || nothing(live.Rules) || nothing(full) || live.Rules.Token != full.Token {
		return out
	}
	was := live.Rules
	out.Token, out.Needs = was.Token, append(slices.Clone(was.Needs), full.Needs...) // a need more takes rights away
	out.TokensPerDay = lower(was.TokensPerDay, full.TokensPerDay)                    // a lower limit takes away too. A higher one, or none, waits
	both := func(a, b []string) []string {
		return slices.DeleteFunc(slices.Clone(a), func(s string) bool { return !slices.Contains(b, s) })
	}
	for _, a := range was.Agents {
		i := slices.IndexFunc(full.Agents, func(b drivers.Rights) bool { return b.Name == a.Name && b.UID == a.UID && b.Client == a.Client })
		if i >= 0 {
			a.Models, a.Operations = both(a.Models, full.Agents[i].Models), both(a.Operations, full.Agents[i].Operations)
			now := full.Agents[i].Limits
			a.Limits = drivers.Limits{UserRequestsPerMinute: lower(a.Limits.UserRequestsPerMinute, now.UserRequestsPerMinute),
				UserTokensPerDay: lower(a.Limits.UserTokensPerDay, now.UserTokensPerDay), TokensPerDay: lower(a.Limits.TokensPerDay, now.TokensPerDay)}
			out.Agents = append(out.Agents, a)
		}
	}
	for op, roles := range was.Roles {
		if out.Roles == nil {
			out.Roles = map[string][]string{}
		}
		out.Roles[op] = both(roles, full.Roles[op])
	}
	for _, t := range was.Tools {
		i := slices.IndexFunc(full.Tools, func(n drivers.Tool) bool {
			return n.Name == t.Name && n.UID == t.UID && n.Backend == t.Backend && n.URL == t.URL && n.ActsAs == t.ActsAs && n.Credential == t.Credential
		})
		if i < 0 {
			continue
		}
		ops, words := map[string]string{}, map[string]string(nil)
		for name, backend := range t.Operations {
			server, call := callOf(&t, backend)
			nowServer, nowCall := callOf(&full.Tools[i], backend)
			if full.Tools[i].Operations[name] == backend && server == nowServer && call == nowCall {
				ops[name] = backend
				if said, there := t.Descriptions[name]; there {
					if words == nil {
						words = map[string]string{}
					}
					words[name] = said
				}
			}
		}
		t.Operations, t.Descriptions = ops, words
		out.Tools = append(out.Tools, withCalls(t, t.API)) // with the document that's live
	}
	return normal(out)
}

// adds says whether an Org's rules in a deploy were its new rules, and gave something that isn't live. Only such a change can be the cause
// of a deploy that fails: what only takes rights away is never left out.
func adds(live, given *orgRules) bool {
	return given != nil && given.Full && hashOf(removals(live, given.Rules)) != hashOf(given.Rules)
}

// takes says whether an Org's rules take away something that `had` gives.
func takes(had *orgRules, now drivers.Rules) bool {
	return had != nil && !nothing(had.Rules) && hashOf(removals(had, now)) != hashOf(had.Rules)
}

// modelsGone says whether a Model that a configuration has was taken away: it's gone, was made again, or has another service, address or key. One
// whose service gives no answer now isn't: it goes with the next batch.
func (r *round) modelsGone(had, now map[string]string) (bool, error) {
	for _, name := range slices.Sorted(maps.Keys(had)) {
		if now[name] == had[name] {
			continue
		}
		m := &v1alpha1.Model{}
		if err := r.k.Get(r.ctx, types.NamespacedName{Name: name}, m); client.IgnoreNotFound(err) != nil {
			return false, err
		} else if err != nil || holds(m, "Available") || !strings.HasPrefix(had[name], string(m.UID)+" ") {
			return true, nil
		}
	}
	return false, nil
}

// hashesOf is each Model's uid and a hash of it, by name.
func hashesOf(models []drivers.Model) map[string]string {
	if len(models) == 0 {
		return nil
	}
	out := map[string]string{}
	for _, m := range models {
		out[m.Name] = string(m.UID) + " " + hashOf(m)
	}
	return out
}

// urgent says whether what's accepted now takes a right away from what's live, or from a deploy that was replaced. Such a change waits for no
// other. Call it after plan.
func (r *round) urgent() (bool, error) {
	state := r.state()
	if state.Replaced {
		return true, nil
	}
	if state.Live != nil {
		if gone, err := r.modelsGone(state.Live.Models, r.models); err != nil || gone {
			return gone, err
		}
	}
	for _, m := range r.members {
		if !m.blocked && takes(m.part(r.part).Live, m.full) {
			return true, nil
		}
	}
	return slices.ContainsFunc(r.leaving, func(h *held) bool {
		p := h.rec.Parts[r.part]
		return p != nil && p.Live != nil && !nothing(p.Live.Rules)
	}), nil
}

// outdated says whether what's accepted now takes a right away from the deploy that's under way. Call it when each member's `chosen` is what that
// deploy gives it. It compares with the Org's rules in full, and not with what plan would choose: an Org whose change waits, or is left out,
// takes nothing away by that.
func (r *round) outdated(d *deploying) (bool, error) {
	var full []drivers.Rules
	for _, m := range r.members {
		if m.blocked {
			continue
		}
		if takes(m.chosen, m.full) {
			return true, nil
		}
		full = append(full, m.full)
	}
	for _, h := range r.leaving {
		if p := h.rec.Parts[r.part]; p != nil && ((d.has(h.rec.OrgUID, p.Deploying) && !nothing(p.Deploying.Rules)) || (d.has(h.rec.OrgUID, p.Live) && !nothing(p.Live.Rules))) {
			return true, nil
		}
	}
	if len(d.Models) == 0 {
		return false, nil
	}
	models, err := r.granted(full)
	if err != nil {
		return false, err
	}
	return r.modelsGone(d.Models, hashesOf(models))
}

// retryAfter is the wait before the next try, after a number of tries.
func retryAfter(tries int) time.Duration {
	d := retryFirst
	for i := 0; i < tries && d < retryLast; i++ {
		d *= 2
	}
	return min(d, retryLast)
}

// --- the steps ---

// plan chooses what each Org gets in the next deploy: its accepted rules, or only what they take away. The second is for an Org whose change was
// refused or is too large, and, while some changes are suspects, for every Org but the one that's tried.
func (r *round) plan() (drivers.Accepted, error) {
	r.trying = ""
	for _, m := range r.members {
		if !m.blocked {
			r.tooLarge(m)
		}
	}
	for _, m := range r.members {
		if !m.blocked && m.part(r.part).Suspect {
			r.trying = m.org.Name
			break
		}
	}
	for _, m := range r.members {
		if m.blocked {
			m.chosen = nil
			continue
		}
		state, full := m.part(r.part), hashOf(m.full)
		if state.Refused != nil && state.Refused.Inputs == full {
			state.Refused.Policy = m.policyHash // a newer policy can give this part the same rules, and they stay refused
		}
		if (r.trying != "" && m.org.Name != r.trying) || (state.Refused != nil && state.Refused.Inputs == full) || r.waits(m) {
			given := removals(state.Live, m.full)
			if m.sizeWith(r.part, &orgRules{Rules: given}, false) > mostLive {
				given = drivers.Rules{Org: m.full.Org} // then the Org gets nothing here, and the other Orgs don't wait for it
			}
			m.chosen = &orgRules{Rules: given, Full: hashOf(given) == full}
			if state.Live != nil {
				m.chosen.Policy = state.Live.Policy
			}
		} else {
			m.chosen = &orgRules{Rules: m.full, Policy: m.policyHash, Full: true}
		}
	}
	return r.accepted()
}

// sizeWith is how large the Org's record can be while this part deploys these rules. With `alone`, it's once they're live, and are deployed
// again in full or in part, without the other part's.
func (m *member) sizeWith(part string, given *orgRules, alone bool) int {
	rec := *m.rec
	rec.Policies, rec.Parts = maps.Clone(rec.Policies), map[string]*orgPart{}
	p := orgPart{}
	for name, was := range m.rec.Parts {
		if name == part {
			p = *was
		} else if !alone {
			rec.Parts[name] = was
		}
	}
	p.Deploying = given
	if alone {
		p.Live = given
	}
	rec.Parts[part] = &p
	if given.Policy != "" && given.Policy == m.policyHash {
		if rec.Policies == nil {
			rec.Policies = map[string]json.RawMessage{}
		}
		rec.Policies[given.Policy] = m.policy
	}
	(&held{rec: &rec}).tidy()
	b, err := json.Marshal(rec)
	if err != nil {
		panic(err) // a bug: these types are JSON
	}
	room := leftRoom(given.Rules)
	if alone {
		room *= 2
	}
	return len(b) + room
}

// tooLarge refuses an Org's rules that don't fit in its record. The AccessPolicy's loop estimated that when it accepted the policy, but what an
// Org's team writes can grow since, such as a Tool's address. The API server would refuse the record, and the loop would stop for every Org.
func (r *round) tooLarge(m *member) {
	p, full := m.part(r.part), hashOf(m.full)
	was := p.Refused
	if was != nil && was.Reason == "TooLarge" {
		p.Refused = nil // it's judged again: the other part's rules count too
	}
	given := &orgRules{Rules: m.full, Policy: m.policyHash, Full: true}
	size := max(m.sizeWith(r.part, given, false), m.sizeWith(r.part, given, true))
	if size <= mostLive {
		return
	}
	p.Suspect = false
	p.Refused = &refusal{Inputs: full, Policy: m.policyHash, Reason: "TooLarge", Message: fmt.Sprintf(
		"the Org's rules need up to %d KiB in the gateway's record, and may need %d KiB. Only what they take away is deployed", (size+1023)>>10, mostLive>>10)}
	if was == nil || was.Inputs != full {
		ctrl.LoggerFrom(r.ctx).Info("an Org's rules are too large for its record, so its change is left out", "provider", r.provider, "part", r.part,
			"org", m.org.Name, "bytes", size)
	}
}

// waits says whether an Org's new policy waits in this part, because the other part deploys another of its policies. Then the record never
// holds more than two. Meanwhile this part takes away what the new policy takes away, and gives nothing new, until that deploy ends.
func (r *round) waits(m *member) bool {
	if m.policyHash == "" || (m.part(r.part).Live != nil && m.part(r.part).Live.Policy == m.policyHash) {
		return false
	}
	for name, p := range m.rec.Parts {
		if d := p.Deploying; name != r.part && d != nil && d.Policy != "" && d.Policy != m.policyHash && (p.Live == nil || p.Live.Policy != d.Policy) {
			return true
		}
	}
	return false
}

// accepted is what the driver gets: each Org's chosen rules, and the Models that they grant.
func (r *round) accepted() (drivers.Accepted, error) {
	documents, err := r.withDocuments()
	if err != nil {
		return drivers.Accepted{}, err
	}
	in := drivers.Accepted{Part: r.part, Documents: documents}
	for _, m := range r.members {
		if m.chosen != nil && !nothing(m.chosen.Rules) {
			in.Orgs = append(in.Orgs, m.chosen.Rules)
		}
	}
	if in.ToolKeys, err = r.toolKeys(in.Orgs); err != nil {
		return drivers.Accepted{}, err
	}
	in.Models, err = r.granted(in.Orgs)
	r.input, r.models = hashOf(in), hashesOf(in.Models)
	return in, err
}

// toolKeys is the key of each Tool that names one, from the Secret that a Platform admin made for its Org. Without such a Secret, the driver leaves out
// this Tool and no other.
func (r *round) toolKeys(orgs []drivers.Rules) ([]drivers.ToolKey, error) {
	var out []drivers.ToolKey
	for _, o := range orgs {
		for _, given := range o.Tools {
			if !given.Credential {
				continue
			}
			t := &v1alpha1.Tool{}
			if err := r.k.Get(r.ctx, types.NamespacedName{Namespace: o.Org.Name, Name: given.Name}, t); apierrors.IsNotFound(err) {
				continue
			} else if err != nil {
				return nil, err
			}
			c := keyNamedBy(t)
			// The rules can be those of an earlier Tool, or of the address before. The driver asks the Secret about the address in the rules.
			if c == nil || t.UID != given.UID {
				continue
			}
			key := drivers.ToolKey{Tool: t.UID, Header: cmp.Or(c.Header, "Authorization"), Prefix: "Bearer ", Key: c.Secret.Key}
			if c.Prefix != nil {
				key.Prefix = *c.Prefix
			}
			s, err := r.k.SecretFor(r.ctx, o.Org.Name, c.Secret.Name)
			if err != nil {
				return nil, err
			}
			if s != nil {
				key.Credential, key.Version = drivers.NewCredential(s), string(s.UID)+"/"+s.ResourceVersion
			}
			out = append(out, key)
		}
	}
	return out, nil
}

// keyNamedBy is the key that a Tool names for its backend, or nil.
func keyNamedBy(t *v1alpha1.Tool) *v1alpha1.BackendCredential {
	switch b := t.Spec.Backend; {
	case b.OpenAPI != nil:
		return b.OpenAPI.Credential
	case b.MCP != nil:
		return b.MCP.Credential
	}
	return nil
}

// granted is each Model that an agent is granted, if it's Available, with the service that serves it. The version of the service's Secret is
// in it, so that a new value gives a new configuration.
func (r *round) granted(orgs []drivers.Rules) ([]drivers.Model, error) {
	if r.part != "models" {
		return nil, nil
	}
	var names []string
	for _, o := range orgs {
		for _, a := range o.Agents {
			names = append(names, a.Models...)
		}
	}
	var out []drivers.Model
	for _, name := range slices.Compact(slices.Sorted(slices.Values(names))) {
		m := &v1alpha1.Model{}
		if err := r.k.Get(r.ctx, types.NamespacedName{Name: name}, m); apierrors.IsNotFound(err) {
			continue
		} else if err != nil {
			return nil, err
		}
		if !holds(m, "Available") {
			continue
		}
		p, err := r.k.Provider(r.ctx, r.platform, m.Spec.Provider)
		if _, known := errors.AsType[*drivers.Error](err); known {
			continue
		} else if err != nil {
			return nil, err
		}
		about := r.platform.Spec.Providers[m.Spec.Provider]
		// The service's driver knows its address: a Platform needs no url for one that's fixed. Without an address, the gateway's driver leaves
		// the Model out.
		address := ""
		if service, ok := r.k.Drivers[about.Driver].(drivers.ModelService); ok {
			open := p
			open.Credential = drivers.Credential{}
			if err := engine.Ask(r.ctx, askGateway, "find the address of the model service "+m.Spec.Provider, func(context.Context) error { address = service.Address(open); return nil }); err != nil {
				return nil, err
			}
		}
		version := ""
		if about.Credential != nil {
			s := &corev1.Secret{}
			if err := r.k.Live.Get(r.ctx, types.NamespacedName{Namespace: r.k.Namespace, Name: about.Credential.Name}, s); apierrors.IsNotFound(err) {
				continue
			} else if err != nil {
				return nil, err
			}
			version = s.ResourceVersion
		}
		out = append(out, drivers.Model{Name: m.Name, UID: m.UID, Upstream: cmp.Or(m.Spec.Upstream, m.Name), API: m.Spec.API, Service: drivers.Service{
			Name: m.Spec.Provider, Driver: about.Driver, URL: address, Auth: catalogue.Drivers().AuthOf(map[string]any{"driver": about.Driver, "config": p.Config}),
			Credential: p.Credential, Version: version,
		}})
	}
	return out, nil
}

func (r *round) render(in drivers.Accepted) (drivers.Rendered, error) {
	var out drivers.Rendered
	err := engine.Ask(r.ctx, askGateway, "make the rules of the gateway "+r.provider+" for "+r.part, func(context.Context) (err error) { out, err = r.driver.Render(r.p, in); return err })
	return out, err
}

// asError is an *Error of a driver, or one that says nothing of what failed: its text could hold a provider's answer.
func asError(err error) *drivers.Error {
	if e, ours := errors.AsType[*drivers.Error](err); ours {
		return e
	}
	return &drivers.Error{Reason: "NoAnswer", Message: fmt.Sprintf("the driver failed, and doesn't say why (%T)", err), Again: true}
}

func deployingMessage(text string) verdict { return verdict{status.Unknown, "Deploying", text} }

// idle is the step while nothing is being deployed: render what's accepted, and deploy it if it isn't live.
func (r *round) idle() (verdict, time.Duration, error) {
	in, err := r.plan()
	if err != nil {
		return verdict{}, 0, err
	}
	state := r.state()
	if f := state.Failed; f != nil && f.Input == r.input && now().Before(state.Next) {
		return verdict{status.False, f.Reason, f.Message}, min(idleLooks, state.Next.Sub(now())), nil
	}
	rendered, err := r.render(in)
	if err != nil {
		return r.failed(err)
	}
	if state.Live != nil && rendered.Hash == state.Live.Hash && !state.Replaced {
		r.g.forget(r.key())
		if err := r.samePolicy(rendered); err != nil {
			return verdict{}, 0, err
		}
		v, after, err := r.check(rendered)
		if err == nil && state.Deploying == nil {
			r.g.says(r.key(), v)
		}
		return v, after, err
	}
	urgent, err := r.urgent()
	if err != nil {
		return verdict{}, 0, err
	}
	if !urgent {
		first := r.g.first(r.key())
		if waited := now().Sub(first); waited < batchWindow {
			return deployingMessage("a change waits for others, to deploy them together"), batchWindow - waited, nil
		}
	}
	if soon := r.g.tooSoon(r.key()); soon > 0 {
		return deployingMessage("a change waits a moment, since the last deploy has only just begun"), soon, nil
	}
	r.g.forget(r.key())
	return r.deploy(rendered, "")
}

// samePolicy is for new rules, or a new policy, whose configuration is live already: the record then names them, with no deploy. An example is
// a role that no agent's operation has: the driver has nothing to write for it.
func (r *round) samePolicy(live drivers.Rendered) error {
	for _, m := range r.members {
		if m.blocked {
			continue
		}
		p := m.part(r.part)
		p.Deploying = nil // nothing is deployed: a stop before the gateway's record was written left it
		if m.chosen.Full && m.chosen.Policy == m.policyHash && (p.Live != nil || !nothing(m.chosen.Rules)) {
			given := *m.chosen
			given.Hash, given.Left = live.Hash, r.leftOut(p, live, given.Rules)
			if r.state().Live.has(m.rec.OrgUID, p.Live) {
				given.Hash, given.Down = p.Live.Hash, p.Live.Down // so the record is written only if something else changed
			}
			another := p.Live == nil || p.Live.Policy != given.Policy
			p.Live, p.Refused = &given, nil
			if another {
				m.keepPolicy()
				m.wentLive(p)
			}
		}
		if m.chosen.Full || m.org.Name == r.trying {
			p.Suspect = false
		}
	}
	return r.writeMembers()
}

// keepPolicy puts the Org's policy in its record.
func (m *member) keepPolicy() {
	if m.policyHash == "" {
		return
	}
	if m.rec.Policies == nil {
		m.rec.Policies = map[string]json.RawMessage{}
	}
	m.rec.Policies[m.policyHash] = m.policy
}

// check asks the gateway whether each copy has the configuration that's live, as the records say. A copy with a configuration that the loop
// doesn't know got it from somebody else: the loop deploys its own again. A copy with an earlier one of the loop's is behind, and the loop waits for it.
// But somebody can also have put that one back, such as from a backup, and then waiting doesn't help. So the loop sends its own again after a while.
// If the gateway has it already, a driver has nothing to write.
func (r *round) check(want drivers.Rendered) (verdict, time.Duration, error) {
	// A copy that doesn't answer for a while, such as one that starts, is Unknown. It's False only once that has lasted notLiveAfter.
	quiet := "copies " + r.key()
	lagging := func(reason, text string) (verdict, time.Duration, error) {
		if since := now().Sub(r.g.first(quiet)); since < notLiveAfter {
			return verdict{status.Unknown, reason, text}, deployLooks, nil
		}
		return verdict{status.False, reason, fmt.Sprintf("for %s: %s", notLiveAfter, text)}, deployLooks, nil
	}
	l, answered, err := r.copies(want)
	if !answered {
		if said := r.g.saidOf(r.key()); said != nil {
			return *said, quickLooks, nil // it's no news that they take a while
		}
		return verdict{status.Unknown, "NoAnswer", "the copies of the gateway haven't all said yet which configuration they have"}, quickLooks, nil
	}
	if err != nil {
		e := asError(err)
		return lagging(e.Reason, "the gateway doesn't say which configuration it uses: "+e.Message)
	}
	wrong := r.onlyItsOwn(&l, r.state().Live.config)
	switch l.Has {
	case "all", "unknown":
		r.g.forget(quiet)
		r.setDown(l, r.state().Live.config)
		if err := r.writeMembers(); err != nil {
			return verdict{}, 0, err
		}
		if len(r.members) == 0 {
			// `want` was made for no Org, and it's what's live. So no rules are in it, also not those of an Org that the driver left out.
			for _, h := range r.leaving {
				if p := h.rec.Parts[r.part]; p != nil {
					p.Live = nil
				}
			}
		}
		if err := r.forgetLeaving(r.state().Live.config); err != nil {
			return verdict{}, 0, err
		}
		if err := r.unused(); err != nil {
			return verdict{}, 0, err
		}
		if l.Has == "unknown" {
			return verdict{status.True, gatewaysDeployed, "the driver can't tell which configuration each copy uses, so this is a guess"}, idleLooks, nil
		}
		if n := len(l.Left); n > 0 {
			// It can go live without another deploy, such as once a Tool's own process has started, or the gateway has an issuer's keys.
			r.repair(want, l.Left)
			return verdict{status.True, gatewaysDeployed, fmt.Sprintf("%d of the Orgs' Tools and Models don't go live. The Published of each Tool and AccessPolicy says why", n)}, deployLooks, nil
		}
		r.g.repaired(r.key())
		return verdict{status.True, gatewaysDeployed, ""}, idleLooks, nil
	}
	var behind []drivers.Left
	for i, c := range l.Copies {
		if c.Hash != "" && c.Hash != want.Hash {
			if slices.Contains(r.state().Deployed, c.Hash) {
				l.Copies[i].Problem = "it still has the earlier configuration " + c.Hash
				behind = append(behind, drivers.Left{What: "copy " + c.Name})
				continue
			}
			if soon := r.g.tooSoon(r.key()); soon > 0 {
				return verdict{status.Unknown, "Deploying", "copy " + c.Name + " has a configuration that the controller didn't deploy"}, soon, nil
			}
			ctrl.LoggerFrom(r.ctx).Info("a copy of a gateway has a configuration that the controller didn't deploy, so it deploys its own again",
				"provider", r.provider, "part", r.part, "copy", c.Name, "hash", c.Hash)
			return r.deploy(want, "copy "+c.Name+" had the configuration "+c.Hash+", which the controller didn't deploy. It deploys its own again. ")
		}
	}
	if len(behind) > 0 {
		r.repair(want, behind)
	}
	return lagging("NoAnswer", copiesMessage(l, want.Hash)+wrong)
}

// repair sends the configuration that's live again, from time to time, while a Tool or a Model of it isn't, or a copy is behind. A Tool's own process
// may have been deleted, or not been written in full, and then waiting doesn't help. It gives nobody a right: this configuration was live at each copy
// already, and the records say so. So they stay as they are, and no Org's Published changes. A failure is only logged: everything else is live.
func (r *round) repair(want drivers.Rendered, down []drivers.Left) {
	try := r.g.repairDue(r.key(), want.Hash, down)
	if try == 0 {
		return
	}
	err := engine.Ask(r.ctx, askGateway, "deploy to the gateway "+r.provider+" again, for "+r.part, func(ctx context.Context) error { return r.driver.Deploy(ctx, r.p, want) })
	log := ctrl.LoggerFrom(r.ctx).WithValues("provider", r.provider, "part", r.part, "hash", want.Hash, "down", len(down), "try", try)
	if err != nil {
		log.Info("the configuration was sent again for what isn't live, and the gateway didn't take it", "message", asError(err).Message)
		return
	}
	log.Info("the configuration was sent again for what isn't live")
}

// unused forgets the part of a gateway that no Org uses, once a configuration without rights is live there. Its record goes when it has no
// part left, so a provider that the Platform no longer names can then go too.
func (r *round) unused() error {
	if len(r.members) > 0 || len(r.leaving) > 0 || r.gwCM == nil {
		return nil
	}
	delete(r.gw.Parts, r.part)
	if len(r.gw.Parts) > 0 {
		return r.writeGateway()
	}
	err := r.k.Delete(r.ctx, r.gwCM, client.Preconditions{UID: &r.gwCM.UID, ResourceVersion: &r.gwCM.ResourceVersion})
	r.gwCM = nil
	return client.IgnoreNotFound(err)
}

// copiesMessage says how many copies have a configuration, and why the others don't.
func copiesMessage(l drivers.Live, hash string) string {
	have, why := 0, []string{}
	for _, c := range l.Copies {
		if c.Hash == hash {
			have++
		} else if c.Problem != "" {
			why = append(why, c.Name+": "+c.Problem)
		}
	}
	text := fmt.Sprintf("%d of %d copies of the gateway say that they have the configuration %s", have, len(l.Copies), hash)
	if len(why) > 0 {
		text += " (" + strings.Join(why, "; ") + ")"
	}
	return text
}

// copies asks the gateway which configuration each copy has. It waits for answerWait only. If the answer isn't there then, `answered` is false, and
// the question goes on: the next run that asks the same gets its answer. So the loop is free for a right that's taken away meanwhile.
func (r *round) copies(want drivers.Rendered) (live drivers.Live, answered bool, err error) {
	g, key := r.g, r.key()
	g.mu.Lock()
	q := g.asked[key]
	if q != nil && q.hash != want.Hash {
		q.stop() // about a configuration that nobody waits for any more
		q = nil
	}
	if q == nil {
		ctx, stop := context.WithCancel(context.WithoutCancel(r.ctx))
		q = &question{hash: want.Hash, done: make(chan struct{}), stop: stop}
		g.asked[key] = q
		driver, p, step := r.driver, r.p, "ask what is live at the gateway "+r.provider+", for "+r.part
		go func() {
			defer stop()
			defer close(q.done)
			q.err = engine.Ask(ctx, askGateway, step, func(ctx context.Context) (err error) { q.live, err = driver.Live(ctx, p, want); return err })
		}()
	}
	g.mu.Unlock()
	select {
	case <-q.done:
	case <-time.After(answerWait):
		return drivers.Live{}, false, nil
	case <-r.ctx.Done():
		return drivers.Live{}, false, r.ctx.Err()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.asked[key] == q {
		delete(g.asked, key) // each answer is used once
	}
	return q.live, true, q.err
}

// sameAsLive says whether a deploy gives the Org what's live already, and its end changes nothing else in the Org's record.
func sameAsLive(p *orgPart, given *orgRules, tried bool) bool {
	l := p.Live
	if l == nil || l.Hash == "" || l.Policy != given.Policy || (given.Full && !l.Full) || !slices.Equal(l.Left, given.Left) || hashOf(l.Rules) != hashOf(given.Rules) {
		return false
	}
	return !(given.Full || tried) || (!p.Suspect && p.Refused == nil) // commit takes these away
}

// deploy writes what's being deployed, and then sends it. A new controller then knows what the gateway can have. The record of an Org whose
// rules stay as they are isn't written: the gateway's record names it.
func (r *round) deploy(rendered drivers.Rendered, note string) (verdict, time.Duration, error) {
	c := config{Hash: rendered.Hash, Kept: map[types.UID]string{}}
	for _, m := range r.members {
		if m.blocked {
			continue
		}
		state := m.part(r.part)
		if m.cm == nil && nothing(m.chosen.Rules) && state.empty() {
			continue // it needs no record
		}
		given := *m.chosen
		given.Hash, given.Left = rendered.Hash, r.leftOut(state, rendered, given.Rules)
		// What the last deploy gave the Org can still be at a copy, if that deploy was replaced. If it left the Org's rules as they were, those
		// are the live ones.
		if r.state().Replaced && takes(cmp.Or(state.Deploying, state.Live), given.Rules) {
			state.Replaced = true
		}
		if sameAsLive(state, &given, m.org.Name == r.trying) && (state.Live.Hash == c.Hash || len(c.Kept) < mostKept) {
			state.Deploying = nil
			if state.Live.Hash != c.Hash {
				c.Kept[m.rec.OrgUID] = state.Live.Hash
			}
			continue
		}
		state.Deploying = &given
		if given.Policy != "" && given.Policy == m.policyHash {
			m.keepPolicy()
		}
	}
	if err := r.writeMembers(); err != nil {
		return verdict{}, 0, err
	}
	state := r.state()
	t := r.target
	state.Target = &t
	state.Deploying = &deploying{config: c, Since: now(), Trying: r.trying, Models: r.models}
	state.deploys(rendered.Hash)
	r.g.deploys(r.key())
	// The same input that failed counts its tries on, so the wait grows. Another input starts again.
	if f := state.Failed; f == nil || f.Input != r.input {
		state.Attempts = 0
	}
	state.Next, state.Failed = time.Time{}, nil
	r.g.forget("copies " + r.key())
	if err := r.writeGateway(); err != nil {
		return verdict{}, 0, err
	}
	return r.send(rendered, note)
}

// send gives the driver the configuration. Trying again soon helps only if the driver says so: otherwise the configuration fails.
func (r *round) send(rendered drivers.Rendered, note string) (verdict, time.Duration, error) {
	err := engine.Ask(r.ctx, askGateway, "deploy to the gateway "+r.provider+", for "+r.part, func(ctx context.Context) error { return r.driver.Deploy(ctx, r.p, rendered) })
	if err == nil {
		r.state().Deploying.Sent = true
		if err := r.writeGateway(); err != nil {
			return verdict{}, 0, err
		}
		return deployingMessage(note + "it waits until each copy of the gateway has the configuration " + rendered.Hash), quickLooks, nil
	}
	if e := asError(err); e.Again {
		return deployingMessage(note + "the gateway doesn't take the configuration yet: " + e.Message), deployLooks, nil
	}
	return r.failed(err)
}

// failed finds whose change makes the gateway fail, from the changes that were in what failed. If it's one Org's, the next deploy leaves it
// out. If it's several, it tries each alone, in the order of their names. Without a change, the gateway itself fails: it tries the same again
// later and later.
func (r *round) failed(err error) (verdict, time.Duration, error) {
	e := asError(err)
	if e.Again {
		return verdict{status.False, e.Reason, e.Message}, deployLooks, nil
	}
	var changed []*member
	for _, m := range r.members {
		if m.blocked {
			continue
		}
		state := m.part(r.part)
		// The gateway can refuse a configuration that it took before, when it's sent again.
		if d := state.Deploying; r.state().Replaced && d != nil && (state.Live == nil || takes(d, state.Live.Rules)) {
			state.Replaced = true
		}
		state.Deploying = nil
		if adds(state.Live, m.chosen) {
			changed = append(changed, m)
		}
	}
	state := r.state()
	state.Deploying = nil
	var v verdict
	switch len(changed) {
	case 0:
		state.Attempts++
		state.Next = now().Add(retryAfter(state.Attempts - 1))
		state.Failed = &failure{Input: r.input, Reason: e.Reason, Message: "the gateway takes no new configuration, also none that only takes rights away: " + e.Message}
		v = verdict{status.False, e.Reason, state.Failed.Message}
	case 1:
		// The driver's words are about the whole configuration, and can name what's another Org's. So the Org's record has only the reason.
		// The Platform's condition and the log have the words: only a Platform admin reads them.
		m := changed[0].part(r.part)
		m.Refused, m.Suspect = &refusal{Inputs: hashOf(changed[0].chosen.Rules), Policy: changed[0].chosen.Policy, Message: "the gateway refused this Org's change: " + e.Reason}, false
		state.Attempts, state.Next, state.Failed = 0, time.Time{}, nil
		ctrl.LoggerFrom(r.ctx).Info("the gateway refused one Org's change, so it's left out", "provider", r.provider, "part", r.part,
			"org", changed[0].org.Name, "reason", e.Reason, "message", e.Message)
		v = deployingMessage("the gateway refused one Org's change (" + e.Message + "). It deploys again without that change, but takes away what the change takes away")
	default:
		for _, m := range changed {
			m.part(r.part).Suspect = true
		}
		state.Attempts, state.Next, state.Failed = 0, time.Time{}, nil
		v = deployingMessage(fmt.Sprintf("the gateway refused a configuration with %d Orgs' changes. It tries them one at a time", len(changed)))
	}
	if err := r.writeMembers(); err != nil {
		return verdict{}, 0, err
	}
	if err := r.writeGateway(); err != nil {
		return verdict{}, 0, err
	}
	if v.status == status.False {
		return v, min(idleLooks, state.Next.Sub(now())), nil
	}
	return v, soonAgain, nil
}

// underWay is the step while a deploy is under way: it waits until each copy has it, and sends it again if it didn't go.
//
// A deploy that gives a right that's taken away since is replaced: a copy that's cut off must not keep that right alive at the others. It's still
// asked about until then, since it can be live already.
func (r *round) underWay() (verdict, time.Duration, error) {
	state := r.state()
	d := state.Deploying
	r.trying = d.Trying
	for _, m := range r.members {
		m.chosen = nil
		// An Org's record may have been committed already, before a stop.
		for _, given := range []*orgRules{m.part(r.part).Deploying, m.part(r.part).Live} {
			if !m.blocked && m.chosen == nil && d.has(m.rec.OrgUID, given) {
				c := *given
				m.chosen = &c
			}
		}
	}
	old, err := r.outdated(d)
	if err != nil {
		return verdict{}, 0, err
	}
	soon := r.g.tooSoon(r.key())
	if old && soon <= 0 {
		return r.replace()
	}
	v, after, err := r.waitFor(d)
	if old {
		after = min(after, soon)
	}
	return v, after, err
}

// replace gives up the deploy that's under way, and deploys what's accepted now. The gateway's record is written first. After a stop, the next
// controller then deploys too, whatever the Orgs' records say, since a copy can have what was given up.
func (r *round) replace() (verdict, time.Duration, error) {
	state := r.state()
	ctrl.LoggerFrom(r.ctx).Info("a right was taken away while a deploy wasn't live yet, so another deploy replaces it", "provider", r.provider,
		"part", r.part, "hash", state.Deploying.Hash)
	state.Deploying, state.Replaced = nil, true
	if err := r.writeGateway(); err != nil {
		return verdict{}, 0, err
	}
	return r.idle()
}

// waitFor asks the copies whether they have the deploy, or sends it again if it did not go.
func (r *round) waitFor(d *deploying) (verdict, time.Duration, error) {
	state := r.state()
	in, err := r.accepted()
	if err != nil {
		return verdict{}, 0, err
	}
	since := now().Sub(d.Since)
	looks := deployLooks
	if since < firstLooks {
		looks = quickLooks
	}
	rendered, err := r.render(in)
	again := err != nil && asError(err).Again
	// What's being deployed may not be made again, such as after a Secret changed, or an Org left. A deploy that was sent may still go live,
	// so the loop waits for it. But it never sends what the records don't name: once a deploy is late, or wasn't sent, the next step deploys
	// what's accepted now. So a right that's taken away is never held back by a deploy that doesn't go.
	if !again && (err != nil || (rendered.Hash != d.Hash && (!d.Sent || since >= notLiveAfter))) {
		state.Deploying, state.Replaced = nil, true // a copy can have it
		if err := r.writeGateway(); err != nil {
			return verdict{}, 0, err
		}
		return deployingMessage("what was being deployed can't be made again. It deploys what's accepted now"), soonAgain, nil
	}
	var resend *drivers.Rendered
	if !again {
		resend = &rendered
	}
	if !d.Sent {
		switch {
		case since >= notLiveAfter && again:
			return r.overdue("the driver doesn't render it again: "+asError(err).Message, nil)
		case since >= notLiveAfter:
			return r.overdue("the gateway doesn't take it", resend)
		case again:
			return deployingMessage("the driver doesn't render the configuration again yet: " + asError(err).Message), deployLooks, nil
		}
		return r.send(rendered, "")
	}

	want := drivers.Rendered{Part: r.part, Hash: d.Hash}
	if !again {
		want = rendered
		want.Hash = d.Hash
	}
	l, answered, asked := r.copies(want)
	wrong := ""
	if answered && asked == nil {
		wrong = r.onlyItsOwn(&l, d.config)
	}
	switch {
	case !answered && since < notLiveAfter:
		return deployingMessage("it waits until each copy of the gateway has the configuration " + d.Hash), quickLooks, nil
	case !answered:
		return r.overdue("the copies haven't all said yet which configuration they have", resend)
	case asked == nil && l.Has == "all":
		return r.commit(l, false)
	case asked == nil && l.Has == "unknown" && since >= l.Wait:
		return r.commit(l, true)
	case asked == nil && l.Has == "unknown":
		return deployingMessage(fmt.Sprintf("the driver can't tell which configuration each copy uses. It's taken as live %s after the deploy", l.Wait)),
			min(looks, l.Wait-since), nil
	}
	var text string
	if asked != nil {
		text = "the gateway doesn't say which configuration it uses: " + asError(asked).Message
	} else {
		text = copiesMessage(l, d.Hash) + wrong
	}
	if since < notLiveAfter {
		return deployingMessage(text), looks, nil
	}
	return r.overdue(text, resend)
}

// overdue is the step for a deploy that isn't live in time. It sends the same configuration again, later and later. Without one to send,
// it only says so.
func (r *round) overdue(text string, resend *drivers.Rendered) (verdict, time.Duration, error) {
	state := r.state()
	late := verdict{status.False, "NotLive", fmt.Sprintf("the configuration isn't live %s after the deploy: %s", notLiveAfter, text)}
	if state.Next.IsZero() {
		state.Next = now().Add(retryAfter(state.Attempts))
		return late, min(deployLooks, state.Next.Sub(now())), r.writeGateway()
	}
	if wait := state.Next.Sub(now()); wait > 0 {
		return late, min(deployLooks, wait), nil
	}
	if resend == nil {
		return late, deployLooks, nil
	}
	state.Attempts++
	state.Next = now().Add(retryAfter(state.Attempts))
	state.Deploying.Sent, state.Replaced = false, true // if the gateway refuses it now, a copy can have it all the same
	if err := r.writeGateway(); err != nil {
		return verdict{}, 0, err
	}
	v, again, err := r.send(*resend, "")
	if err != nil || v.status != status.Unknown {
		return v, again, err
	}
	return late, again, nil
}

// commit records that a deploy is live, in each Org's record and then in the gateway's. A stop between two writes leaves the deploy under
// way, and the next step commits again. What doesn't go live is written with the rules, so that no record ever says that it's live.
func (r *round) commit(l drivers.Live, guess bool) (verdict, time.Duration, error) {
	state := r.state()
	d := state.Deploying
	for _, m := range r.members {
		if m.blocked {
			continue
		}
		p := m.part(r.part)
		p.Replaced = false
		switch {
		case d.has(m.rec.OrgUID, p.Deploying):
			was := p.Live
			p.Live, p.Deploying = p.Deploying, nil
			m.wentLive(p)
			if p.Live.Full || m.org.Name == d.Trying {
				p.Suspect = false
			}
			if p.Live.Full {
				p.Refused = nil
			}
			if was != nil && was.Full && was.Policy == p.Live.Policy && hashOf(was.Rules) == hashOf(p.Live.Rules) {
				p.Live.Full = true // the same rules were deployed again, and they're still the whole of that policy
			}
		case d.has(m.rec.OrgUID, p.Live): // its rules stay as they were, or they were committed before a stop
		default: // not in this configuration
			p.Live, p.Deploying = nil, nil
		}
	}
	r.setDown(l, d.config)
	if err := r.writeMembers(); err != nil {
		return verdict{}, 0, err
	}
	// An Org that left during the deploy still has its rules in it. Its record stays, and says so, until a deploy without it is live.
	for _, h := range r.leaving {
		if p := h.rec.Parts[r.part]; p != nil && d.has(h.rec.OrgUID, p.Deploying) {
			p.Live, p.Deploying = p.Deploying, nil
			h.wentLive(p)
		}
	}
	if err := r.forgetLeaving(d.config); err != nil {
		return verdict{}, 0, err
	}
	state.Live, state.Deploying, state.Replaced = &liveConfig{config: d.config, Guess: guess, Models: d.Models}, nil, false
	state.Attempts, state.Next, state.Failed = 0, time.Time{}, nil
	if err := r.writeGateway(); err != nil {
		return verdict{}, 0, err
	}
	return r.idle()
}

// forgetLeaving changes the records of Orgs that don't use the gateway any more, now that the configuration `live` is live. A record whose
// rules give rights in it stays, with only those. Any other loses this part, and a record that has nothing left is deleted.
func (r *round) forgetLeaving(live config) error {
	var stay []*held
	for _, h := range r.leaving {
		p := h.rec.Parts[r.part]
		if p == nil {
			continue // it has only the other part
		}
		if live.has(h.rec.OrgUID, p.Live) && !nothing(p.Live.Rules) {
			p.Deploying, p.Refused, p.Suspect = nil, nil, false
		} else {
			delete(h.rec.Parts, r.part)
		}
		h.tidy()
		if len(h.rec.Parts) == 0 {
			if err := r.k.Delete(r.ctx, h.cm, client.Preconditions{UID: &h.cm.UID, ResourceVersion: &h.cm.ResourceVersion}); client.IgnoreNotFound(err) != nil {
				return err
			}
			continue
		}
		cm, err := keep(r.ctx, r.k, h.cm, h.cm.Name, h.cm.Labels, h.rec)
		if err != nil {
			return err
		}
		h.cm = cm
		if h.rec.Parts[r.part] != nil {
			stay = append(stay, h)
		}
	}
	r.leaving = stay
	return nil
}

func (r *round) writeMembers() error {
	for _, m := range r.members {
		if m.blocked {
			continue
		}
		m.tidy()
		if m.cm == nil && len(m.rec.Parts) == 0 {
			continue
		}
		labels := map[string]string{engine.OwnerLabel: string(m.org.UID), gatewayLabel: r.provider}
		cm, err := keep(r.ctx, r.k, m.cm, orgRecordName(m.org.Name, r.provider), labels, m.rec)
		if err != nil {
			return err
		}
		m.cm = cm
	}
	return nil
}

func (r *round) writeGateway() error {
	cm, err := keep(r.ctx, r.k, r.gwCM, gatewayRecordName(r.provider), map[string]string{gatewayLabel: r.provider}, r.gw)
	if err != nil {
		return err
	}
	r.gwCM = cm
	return nil
}
