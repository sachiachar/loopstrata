package loops_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/types"

	"loopstrata.org/controller/drivers"
)

// The stand-ins for an identity provider, for what runs sandboxes and for a trace store. They're in test files only, so no program can have them.
//
// Each has a product, which keeps what was written, and a driver, which keeps nothing: a new controller gets a new driver for the same product.
// The drivers do what docs/CONTROLLER.md asks of the real ones, one write at a time.

// fuse stops a controller after some writes, as if it was killed: what it wrote is there, it gets no answer, and it can do nothing more.
// It counts what goes to the API server (crash_test.go) and to the products.
type fuse struct {
	mu    sync.Mutex
	left  int // writes until it burns
	burnt chan struct{}
}

func newFuse(writes int) *fuse { return &fuse{left: writes, burnt: make(chan struct{})} }

func (f *fuse) isBurnt() bool {
	if f == nil {
		return false
	}
	select {
	case <-f.burnt:
		return true
	default:
		return false
	}
}

// write does one, unless the controller is dead. It says whether the controller still lives to see the answer.
func (f *fuse) write(do func()) bool {
	if f == nil {
		do()
		return true
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.isBurnt() {
		return false
	}
	do()
	if f.left--; f.left == 0 {
		close(f.burnt)
		return false
	}
	return true
}

// product is what all products have.
type product struct {
	mu      sync.Mutex
	down    bool
	hangs   bool
	crashes bool
	writes  int
	// failAt makes the product go down at that write, before it's done. 0 for never.
	failAt int
}

func (p *product) set(change func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	change()
}

func (p *product) written() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.writes
}

// ask is what each call begins with. It's called with the lock.
func (p *product) ask(ctx context.Context, f *fuse) error {
	if p.crashes {
		panic("at the password " + password)
	}
	if p.hangs {
		p.mu.Unlock()
		<-ctx.Done()
		p.mu.Lock()
	}
	if p.down || f.isBurnt() || ctx.Err() != nil {
		return drivers.TryAgain("the stand-in doesn't answer")
	}
	return nil
}

func (p *product) write(ctx context.Context, f *fuse, do func()) error {
	if p.failAt > 0 && p.writes+1 == p.failAt {
		p.down, p.failAt = true, 0
	}
	if err := p.ask(ctx, f); err != nil {
		return err
	}
	if !f.write(func() { do(); p.writes++ }) {
		return drivers.TryAgain("the answer was lost")
	}
	return nil
}

// --- identity ---

type login struct {
	product
	places   map[string]place
	accounts map[string]account // by `<org>/<agent>`
	secrets  int
	kept     int
}

type place struct {
	mark  types.UID
	roles []string
}

func (l *login) get(name string) place {
	l.mu.Lock()
	defer l.mu.Unlock()
	p := l.places[name]
	p.roles = slices.Sorted(slices.Values(p.roles))
	return p
}

func (l *login) put(name string, p place) { l.set(func() { l.places[name] = p }) }

type loginDriver struct {
	*login
	fuse *fuse
}

func (loginDriver) Hosts(drivers.Provider) []string { return nil }

func (d loginDriver) Check(ctx context.Context, _ drivers.Provider) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.ask(ctx, d.fuse)
}

func (d loginDriver) KeepOrg(ctx context.Context, _ drivers.Provider, o drivers.Org, roles []string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.ask(ctx, d.fuse); err != nil {
		return "", err
	}
	there, ok := d.places[o.Name]
	if !ok {
		// The mark is in the same write. With one of its own, a controller that's killed between the two leaves a place that's nobody's.
		there = place{mark: o.UID}
		if err := d.write(ctx, d.fuse, func() { d.places[o.Name] = there }); err != nil {
			return "", err
		}
	}
	if there.mark != o.UID {
		return "", drivers.NotOurs("organization "+o.Name, o.UID)
	}
	for _, r := range roles {
		if !slices.Contains(there.roles, r) {
			there.roles = append(slices.Clone(there.roles), r)
			if err := d.write(ctx, d.fuse, func() { d.places[o.Name] = there }); err != nil {
				return "", err
			}
		}
	}
	for _, r := range there.roles {
		if !slices.Contains(roles, r) {
			there.roles = slices.DeleteFunc(slices.Clone(there.roles), func(x string) bool { return x == r })
			if err := d.write(ctx, d.fuse, func() { d.places[o.Name] = there }); err != nil {
				return "", err
			}
		}
	}
	return "org/" + o.Name, nil // its own name for it, so that nobody can work it out
}

func (d loginDriver) RemoveOrg(ctx context.Context, _ drivers.Provider, o drivers.Org) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.ask(ctx, d.fuse); err != nil {
		return err
	}
	there, ok := d.places[o.Name]
	if !ok {
		return nil
	}
	if there.mark != o.UID {
		return drivers.NotOurs("organization "+o.Name, o.UID)
	}
	return d.write(ctx, d.fuse, func() { delete(d.places, o.Name) })
}

// Token calls nobody, as Keycloak's driver doesn't. Only the place that KeepOrg gave the Org has an issuer.
func (loginDriver) Token(_ drivers.Provider, o drivers.Org, place, audience string) (drivers.Token, error) {
	if place != "org/"+o.Name {
		return drivers.Token{}, drivers.Refused("the Org %s has no place of its own yet", o.Name)
	}
	issuer := "https://auth.example.net/" + place
	return drivers.Token{Issuer: issuer, Keys: issuer + "/keys", Audience: audience, Agent: "azp", Roles: "roles"}, nil
}

// SignIn is of the provider's address, so that another provider is another issuer.
func (loginDriver) SignIn(p drivers.Provider, o drivers.Org, place string) (drivers.SignIn, error) {
	if place != "org/"+o.Name {
		return drivers.SignIn{}, drivers.Refused("the Org %s has no place of its own yet", o.Name)
	}
	issuer := p.URL + "/" + place
	return drivers.SignIn{Issuer: issuer, Keys: issuer + "/keys", Algorithms: []string{"RS256"}, Org: drivers.SignInOf{From: "claims.iss", Is: issuer},
		User: "claims.sub", Roles: "claims.roles", Person: "claims.person"}, nil
}

var _ drivers.Tokens = loginDriver{}

// account is an agent's client. Its id has the uid, as Keycloak's driver does it, and its secret is another one each time that it's made or renewed.
type account struct {
	mark      types.UID // the Org's
	agent     types.UID
	id        string
	secret    string
	audiences []string
}

func (l *login) accountOf(org, agent string) (account, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	a, there := l.accounts[org+"/"+agent]
	return a, there
}

// asks is how often KeepAgent was called.
func (l *login) asks() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.kept
}

func (d loginDriver) KeepAgent(ctx context.Context, p drivers.Provider, o drivers.Org, place string, a drivers.Agent, audiences []string, renew bool) (drivers.AgentClient, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.kept++
	if err := d.ask(ctx, d.fuse); err != nil {
		return drivers.AgentClient{}, err
	}
	if place != "org/"+o.Name {
		return drivers.AgentClient{}, drivers.Refused("the Org %s has no place of its own yet", o.Name)
	}
	key := o.Name + "/" + a.Name
	there, ok := d.accounts[key]
	if ok && there.mark != o.UID {
		return drivers.AgentClient{}, drivers.NotOurs("client "+key, o.UID)
	}
	want := there
	if !ok || there.agent != a.UID || renew {
		d.secrets++
		want = account{mark: o.UID, agent: a.UID, id: "agent-" + o.Name + "--" + a.Name + "-" + string(a.UID[:8]), secret: fmt.Sprintf("%s-%d", password, d.secrets)}
	}
	want.audiences = slices.Sorted(slices.Values(audiences))
	if !ok || there.agent != want.agent || there.secret != want.secret || !slices.Equal(there.audiences, want.audiences) {
		if err := d.write(ctx, d.fuse, func() {
			if d.accounts == nil {
				d.accounts = map[string]account{}
			}
			d.accounts[key] = want
		}); err != nil {
			return drivers.AgentClient{}, err
		}
	}
	return drivers.AgentClient{ID: want.id, Audience: "for-" + want.id, Secret: drivers.SecretText(want.secret)}, nil
}

func (d loginDriver) RemoveAgent(ctx context.Context, _ drivers.Provider, o drivers.Org, place string, a drivers.Agent) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	key := o.Name + "/" + a.Name
	there, is := d.accounts[key]
	switch {
	case place != "org/"+o.Name:
		return drivers.Refused("the Org %s has no place of its own yet", o.Name)
	case !is:
		return d.ask(ctx, d.fuse)
	case there.mark != o.UID || there.agent != a.UID:
		return drivers.NotOurs("client "+key, o.UID)
	}
	return d.write(ctx, d.fuse, func() { delete(d.accounts, key) })
}

func (d loginDriver) Agents(ctx context.Context, _ drivers.Provider, o drivers.Org, place string) (all []drivers.Agent, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if place != "org/"+o.Name {
		return nil, drivers.Refused("the Org %s has no place of its own yet", o.Name)
	}
	for key, is := range d.accounts {
		if name, ours := strings.CutPrefix(key, o.Name+"/"); ours && is.mark == o.UID {
			all = append(all, drivers.Agent{Name: name, UID: is.agent})
		}
	}
	return all, d.ask(ctx, d.fuse)
}

func (loginDriver) TokenRequests(p drivers.Provider, o drivers.Org, place, audience string) (drivers.TokenRequests, error) {
	if p.Credential.Has("password") {
		panic("the credential is given to a method that calls nobody")
	}
	form := map[string]string{"grant_type": "exchange", "audience": audience}
	return drivers.TokenRequests{Address: "https://auth.example.net/" + place + "/token", User: drivers.TokenRequest{Form: form, TokenIn: "subject_token"},
		Agent: drivers.TokenRequest{Form: map[string]string{"grant_type": "client_credentials"}}}, nil
}

// --- sandboxes ---

// ate keeps the spaces, and the list of which space may read which namespace. The part that uses the list reads it only when it starts.
type ate struct {
	product
	spaces   map[string]bool
	readers  map[reader]bool
	changed  time.Time       // the first change of the list since the start
	inForce  map[reader]bool // the list as it was read at the start
	restarts int
	share    time.Duration // how long a change of the list waits for others. It's a minute in docs/CONTROLLER.md#org

	templates map[string]drivers.Template // these two by space and name
	boxes     map[string]*box
	stuck     bool                           // it writes no limits
	sticks    bool                           // it stops no sandbox
	starts    func(space, name string) error // says how a start ends. notYet for one that goes on. Without it, each one answers
	apart     bool                           // a start fails between two calls, as Substrate's do: the sandbox is seen as crashed before Start says why
	forgets   bool                           // and Start never says why
}

// box is a sandbox.
type box struct {
	drivers.Sandbox
	only  []drivers.Reach
	runs  int // how often it was started
	stops int // how often it was suspended

	late []error // what the next calls of Start answer, after a start that failed apart. A nil says that it's still on its way
}

var notYet = errors.New("it goes on")

type reader struct{ space, namespace string }

// readersOf is the spaces that can read a namespace now.
func (a *ate) readersOf(namespace string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for r := range a.inForce {
		if r.namespace == namespace {
			out = append(out, r.space)
		}
	}
	slices.Sort(out)
	return out
}

func (a *ate) restartsNow() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.restarts
}

func (a *ate) has(space string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.spaces[space]
}

type ateDriver struct {
	*ate
	fuse *fuse
}

func (ateDriver) Hosts(drivers.Provider) []string { return nil }

func (d ateDriver) Check(ctx context.Context, _ drivers.Provider) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.ask(ctx, d.fuse)
}

func (d ateDriver) KeepSpace(ctx context.Context, _ drivers.Provider, o drivers.Org) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.ask(ctx, d.fuse); err != nil {
		return "", err
	}
	if !d.spaces[o.Marked()] {
		if err := d.write(ctx, d.fuse, func() { d.spaces[o.Marked()] = true }); err != nil {
			return "", err
		}
	}
	return o.Marked(), nil
}

// LetRead is done once the list is in force. It never waits: until then the answer is "try again", and a later call restarts what reads the
// list. When that's due is in the product, so a new controller doesn't forget it.
func (d ateDriver) LetRead(ctx context.Context, _ drivers.Provider, space, namespace string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.ask(ctx, d.fuse); err != nil {
		return err
	}
	want := reader{space, namespace}
	for r := range d.readers {
		// Such as the space of an earlier Org of this name, whose sandboxes could read the new one's Secrets.
		if r.namespace == namespace && r.space != space {
			return &drivers.Error{Reason: "NotOurs", Message: "another space may read the Secrets in " + namespace + ". It was left as it is. Take it off the list"}
		}
	}
	if d.inForce[want] {
		return nil // no restart without a change: each one holds up the agents of every Org
	}
	if !d.readers[want] {
		if err := d.write(ctx, d.fuse, func() {
			d.readers[want] = true
			if d.changed.IsZero() {
				d.changed = time.Now()
			}
		}); err != nil {
			return err
		}
	}
	if time.Since(d.changed) < d.share {
		return drivers.TryAgain("the credential provider restarts soon, to read the list")
	}
	return d.write(ctx, d.fuse, func() { d.inForce, d.changed, d.restarts = maps.Clone(d.readers), time.Time{}, d.restarts+1 })
}

// RemoveSpace refuses a space that isn't empty, as Substrate does. Nothing is restarted.
func (d ateDriver) RemoveSpace(ctx context.Context, _ drivers.Provider, o drivers.Org) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.ask(ctx, d.fuse); err != nil {
		return err
	}
	for _, in := range slices.Concat(slices.Collect(maps.Keys(d.boxes)), slices.Collect(maps.Keys(d.templates))) {
		if strings.HasPrefix(in, o.Marked()+"/") {
			return drivers.Refused("there's still something in the space %s", o.Marked())
		}
	}
	if d.spaces[o.Marked()] {
		if err := d.write(ctx, d.fuse, func() { delete(d.spaces, o.Marked()) }); err != nil {
			return err
		}
	}
	if its := (reader{o.Marked(), o.Name}); d.readers[its] {
		return d.write(ctx, d.fuse, func() { delete(d.readers, its) })
	}
	return nil
}

func (d ateDriver) KeepTemplate(ctx context.Context, _ drivers.Provider, space string, t drivers.Template) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.ask(ctx, d.fuse); err != nil {
		return err
	}
	if there, is := d.templates[space+"/"+t.Name]; is {
		if !reflect.DeepEqual(there, t) {
			return drivers.Refused("there's another template with the name %s", t.Name)
		}
		return nil
	}
	return d.write(ctx, d.fuse, func() { d.templates[space+"/"+t.Name] = t })
}

func (d ateDriver) Templates(ctx context.Context, _ drivers.Provider, space string) (names []string, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for name := range d.templates {
		if in, of, _ := strings.Cut(name, "/"); in == space {
			names = append(names, of)
		}
	}
	return names, d.ask(ctx, d.fuse)
}

func (d ateDriver) RemoveTemplate(ctx context.Context, _ drivers.Provider, space, name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, is := d.templates[space+"/"+name]; !is {
		return d.ask(ctx, d.fuse)
	}
	return d.write(ctx, d.fuse, func() { delete(d.templates, space+"/"+name) })
}

func (d ateDriver) Sandboxes(ctx context.Context, _ drivers.Provider, space string) (all []drivers.Sandbox, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for name, b := range d.boxes {
		if strings.HasPrefix(name, space+"/") {
			all = append(all, b.Sandbox)
		}
	}
	return all, d.ask(ctx, d.fuse)
}

// Start does one write for each step, so that a test can stop the controller after any of them.
func (d ateDriver) Start(ctx context.Context, _ drivers.Provider, space string, s drivers.Start) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.ask(ctx, d.fuse); err != nil {
		return false, err
	}
	key := space + "/" + s.Name
	if _, is := d.templates[space+"/"+s.Template]; !is {
		return false, drivers.Refused("there's no template %s", s.Template)
	}
	if d.boxes[key] == nil {
		if err := d.write(ctx, d.fuse, func() {
			d.boxes[key] = &box{Sandbox: drivers.Sandbox{Name: s.Name, Template: s.Template, State: drivers.Stopped}}
		}); err != nil {
			return false, err
		}
	}
	b := d.boxes[key]
	switch {
	case b.Template != s.Template:
		return false, drivers.Refused("the sandbox %s is of another template", s.Name)
	case len(b.late) > 0:
		err := b.late[0]
		b.late = b.late[1:]
		return false, err
	case b.State == drivers.Crashed:
		return false, &drivers.Error{Reason: "Crashed", Message: "the sandbox " + s.Name + " has crashed"}
	}
	if err := d.limit(ctx, b, s.Only); err != nil {
		return false, err
	}
	if b.State == drivers.Stopped {
		if err := d.write(ctx, d.fuse, func() { b.State, b.runs = drivers.Starting, b.runs+1 }); err != nil {
			return false, err
		}
	}
	if b.State == drivers.Starting && d.starts != nil {
		if err := d.starts(space, s.Name); errors.Is(err, notYet) {
			return false, nil
		} else if err != nil {
			b.State = drivers.Crashed
			if d.apart {
				if !d.forgets {
					b.late = []error{nil, err}
				}
				return false, nil
			}
			return false, err
		}
	}
	b.State = drivers.Running
	return true, nil
}

func (d ateDriver) limit(ctx context.Context, b *box, only []drivers.Reach) error {
	want := append([]drivers.Reach{}, only...) // never nil: nil is a sandbox without a policy
	if reflect.DeepEqual(b.only, want) {
		return nil
	}
	if d.stuck {
		return drivers.TryAgain("the stand-in writes no limits")
	}
	return d.write(ctx, d.fuse, func() { b.only = want })
}

func (d ateDriver) Limit(ctx context.Context, _ drivers.Provider, space, name string, only []drivers.Reach) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.ask(ctx, d.fuse); err != nil {
		return err
	}
	b := d.boxes[space+"/"+name]
	if b == nil {
		return drivers.TryAgain("there's no sandbox %s", name)
	}
	return d.limit(ctx, b, only)
}

func (d ateDriver) Reaches(ctx context.Context, _ drivers.Provider, space, name string) ([]drivers.Reach, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if b := d.boxes[space+"/"+name]; b != nil {
		return slices.Clone(b.only), d.ask(ctx, d.fuse)
	}
	return nil, d.ask(ctx, d.fuse)
}

func (d ateDriver) Stop(ctx context.Context, _ drivers.Provider, space, name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	b := d.boxes[space+"/"+name]
	switch {
	case b == nil:
		return drivers.Refused("there's no sandbox %s", name)
	case b.State == drivers.Stopped:
		return d.ask(ctx, d.fuse)
	case d.sticks:
		return drivers.TryAgain("the stand-in stops nothing")
	}
	return d.write(ctx, d.fuse, func() { b.State, b.stops = drivers.Stopped, b.stops+1 })
}

func (d ateDriver) Remove(ctx context.Context, _ drivers.Provider, space, name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.boxes[space+"/"+name] == nil {
		return d.ask(ctx, d.fuse)
	}
	return d.write(ctx, d.fuse, func() { delete(d.boxes, space+"/"+name) })
}

// --- traces ---

// tracing is a trace store without an API for projects: a person makes them. By the store's name, it has whose each project is, and which
// keys can read, and which addresses keep agents from that. A store that isn't there has a project for whoever asks, and a key that only writes.
type tracing struct {
	product
	owners  map[string]types.UID
	reads   map[string]bool
	guarded map[string]bool
}

type tracingDriver struct {
	*tracing
	fuse *fuse
}

func (tracingDriver) Hosts(drivers.Provider) []string { return nil }

func (d tracingDriver) Check(ctx context.Context, _ drivers.Provider) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.ask(ctx, d.fuse)
}

func (d tracingDriver) KeepProject(ctx context.Context, p drivers.Provider, o drivers.Org) (drivers.Project, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.ask(ctx, d.fuse); err != nil {
		return drivers.Project{}, err
	}
	to, err := url.Parse(p.URL)
	if err != nil {
		return drivers.Project{}, drivers.Refused("its url can't be read")
	}
	name, _, _ := strings.Cut(to.Hostname(), ".")
	if owner, ok := d.owners[name]; ok && owner != o.UID {
		return drivers.Project{}, drivers.NotOurs("the project of "+name, o.UID)
	}
	key, err := p.Credential.Value("secret-key", to)
	if err != nil {
		return drivers.Project{}, err
	}
	return drivers.Project{ID: "project/" + o.Name, Host: to.Hostname(), Address: to.JoinPath("otel").String(), Headers: drivers.SecretHeaders{"Authorization": name + " " + key}, WriteOnly: !d.reads[name] || d.guarded[name], ByAddress: d.reads[name] && d.guarded[name]}, nil
}

// products is one of each. They outlive a controller.
type products struct {
	login   *login
	ate     *ate
	tracing *tracing
}

func newProducts() products {
	return products{&login{places: map[string]place{}}, &ate{spaces: map[string]bool{}, readers: map[reader]bool{}, inForce: map[reader]bool{}, share: 1500 * time.Millisecond,
		templates: map[string]drivers.Template{}, boxes: map[string]*box{}},
		&tracing{owners: map[string]types.UID{}, reads: map[string]bool{}, guarded: map[string]bool{}}}
}

// drivers is what one controller gets. Its fuse is nil if nothing stops it.
func (p products) drivers(f *fuse) drivers.Set {
	return drivers.Set{"keycloak": loginDriver{p.login, f}, "substrate": ateDriver{p.ate, f}, "langfuse": tracingDriver{p.tracing, f}}
}
