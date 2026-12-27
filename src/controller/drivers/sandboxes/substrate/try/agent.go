package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/drivers/sandboxes/substrate"
)

const (
	audience = "loopstrata-broker"
	made     = "made-up-for-this-try" // the Secret's value. driver.sh writes it, and no real one is ever here
)

// agent is what runs in the sandboxes. It answers at /readyz once all of this is so. What it finds is in its log, and that's in the worker's.
//
//	WAIT      it has run for so long
//	REACH     these addresses give 200, and REFUSED give nothing
//	EXIT      it ends at once
func agent() {
	if os.Getenv("EXIT") != "" {
		os.Exit(3)
	}
	began := time.Now()
	wait, _ := time.ParseDuration(os.Getenv("WAIT"))
	get := func(address string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		r, _ := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		r.Header.Set("Authorization", "nothing")
		r.Header.Set("X-Key", "nothing")
		answer, err := http.DefaultClient.Do(r)
		if err != nil {
			return err
		}
		defer answer.Body.Close()
		if text, _ := io.ReadAll(io.LimitReader(answer.Body, 300)); answer.StatusCode != http.StatusOK {
			return fmt.Errorf("%d %s", answer.StatusCode, text)
		}
		return nil
	}
	http.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		wrong := []string{}
		if time.Since(began) < wait {
			wrong = append(wrong, "too early")
		}
		for _, a := range strings.Fields(os.Getenv("REACH")) {
			if err := get(a); err != nil {
				wrong = append(wrong, a+": "+err.Error())
			}
		}
		for _, a := range strings.Fields(os.Getenv("REFUSED")) {
			if get(a) == nil {
				wrong = append(wrong, a+": it answered")
			}
		}
		if len(wrong) > 0 {
			fmt.Println("not ready:", strings.Join(wrong, "; "))
			http.Error(w, "not ready", http.StatusServiceUnavailable)
		}
	})
	fmt.Println(http.ListenAndServe(":8080", nil))
	os.Exit(1)
}

// echo is a Service of the Org's. At /proof it wants the proof of the sandbox, and at /secret the Secret's value.
func echo() {
	http.HandleFunc("GET /proof", func(w http.ResponseWriter, r *http.Request) {
		var claims struct {
			Audience any    `json:"aud"`
			Subject  string `json:"sub"`
		}
		parts := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), ".")
		if len(parts) == 3 {
			text, _ := base64.RawURLEncoding.DecodeString(parts[1])
			_ = json.Unmarshal(text, &claims)
		}
		if !strings.Contains(fmt.Sprint(claims.Audience), audience) {
			http.Error(w, "no proof", http.StatusForbidden)
		}
	})
	http.HandleFunc("GET /secret", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Key") != "Key "+made {
			http.Error(w, "not the Secret's value", http.StatusForbidden)
		}
	})
	fmt.Println(http.ListenAndServe(":8080", nil))
	os.Exit(1)
}

// sandboxes tries the driver's part for agents, in the space of the Org `org`. In that Org's namespace, driver.sh made the Service echo and the Secret key.
func sandboxes(ctx context.Context, d *substrate.Driver, space, org, image string) {
	none := drivers.Provider{}
	host := "http://echo." + org + ".svc"
	broker := drivers.Reach{Hosts: []string{"echo." + org + ".svc"}, Plain: true, Add: []drivers.Added{{Header: "Authorization", Prefix: "Bearer ", Proof: audience}}}
	key := drivers.Reach{Hosts: []string{"key." + org + ".svc"}, Plain: true, Add: []drivers.Added{{Header: "X-Key", Prefix: "Key ", Secret: &drivers.SecretKey{Namespace: org, Name: "key", Key: "value"}}}}
	public := drivers.Reach{Hosts: []string{"kubernetes.io"}}
	template := func(name string, env map[string]string) drivers.Template {
		return drivers.Template{Name: name, Image: image, Port: 8080, Ready: "/readyz", Env: env, CPU: 100, Memory: 128 << 20, Within: 90 * time.Second}
	}
	keep := func(t drivers.Template) {
		for range 2 {
			err := d.KeepTemplate(ctx, none, space, t)
			check(err == nil, "the template %s: %v", t.Name, err)
		}
	}
	start := func(name, of string, only []drivers.Reach, within time.Duration) error {
		began := time.Now()
		for ctx.Err() == nil {
			short, cancel := context.WithTimeout(ctx, 15*time.Second) // as the loop does
			up, err := d.Start(short, none, space, drivers.Start{Name: name, Template: of, Only: only, Within: within})
			cancel()
			if up || err != nil {
				fmt.Printf("      %s after %.1f s: %v\n", name, time.Since(began).Seconds(), err)
				return err
			}
			time.Sleep(200 * time.Millisecond)
		}
		return ctx.Err()
	}
	state := func(name string) drivers.SandboxState {
		all, err := d.Sandboxes(ctx, none, space)
		check(err == nil, "the list of sandboxes: %v", err)
		for _, s := range all {
			if s.Name == name {
				return s.State
			}
		}
		return "none"
	}

	// A delete can fail and work later, so the loop asks again. Here it's counted.
	remove := func(name string) {
		began, last := time.Now(), ""
		for n := 1; ; n++ {
			err := d.Remove(ctx, none, space, name)
			if err != nil {
				last = err.Error()
			}
			if reason(err) == "NoAnswer" && time.Since(began) < 40*time.Second {
				time.Sleep(time.Second)
				continue
			}
			check(err == nil && state(name) == "none", "%s goes, at try %d, after %.1f s. The last error: %s", name, n, time.Since(began).Seconds(), last)
			return
		}
	}

	full := template("helper--v1-abc123", map[string]string{"REACH": host + "/proof http://key." + org + ".svc/secret https://kubernetes.io/", "REFUSED": "https://example.com/ http://other." + org + ".svc/proof"})
	keep(full)
	other := full
	other.Memory *= 2
	err := d.KeepTemplate(ctx, none, space, other)
	check(reason(err) == "Refused", "another template under that name: %v", err)
	err = start(full.Name, full.Name, []drivers.Reach{broker, key, public}, 2*time.Minute)
	check(err == nil && state(full.Name) == drivers.Running, "it runs, and reached what it may, with the proof and the Secret added, and nothing else: %v", err)
	check(d.Limit(ctx, none, space, full.Name, []drivers.Reach{broker}) == nil, "a running one may reach less")
	check(d.Limit(ctx, none, space, full.Name, nil) == nil, "and nothing")

	slow := template("slow--v1-abc123", map[string]string{"WAIT": "25s"})
	keep(slow)
	err = start(slow.Name, slow.Name, nil, 2*time.Minute)
	check(err == nil, "one that needs longer than a call of the loop starts: %v", err)

	began := time.Now()
	never := template("never--v1-abc123", map[string]string{"WAIT": "1h"})
	never.Within = 10 * time.Second
	keep(never)
	err = start(never.Name, never.Name, nil, time.Minute)
	check(reason(err) == "StartFailed" && state(never.Name) == drivers.Crashed, "one that never answers: %v, after %.0f s", err, time.Since(began).Seconds())
	err = start(never.Name, never.Name, nil, time.Minute)
	check(reason(err) == "Crashed", "and it isn't started again: %v", err)
	remove(never.Name)
	for range 3 { // Substrate stops a start whose caller leaves, and that can be in the middle of a step
		err = start(never.Name, never.Name, nil, 3*time.Second)
		check(reason(err) == "StartFailed", "one that has less time than its template: %v", err)
		remove(never.Name)
	}

	ends := template("ends--v1-abc123", map[string]string{"EXIT": "1"})
	ends.Within = 20 * time.Second
	keep(ends)
	err = start(ends.Name, ends.Name, nil, time.Minute)
	check(reason(err) == "StartFailed", "one whose program ends at once: %v", err)

	large := template("large--v1-abc123", nil)
	large.CPU = 900000
	keep(large)
	err = start(large.Name, large.Name, nil, time.Minute)
	check(reason(err) == "NoAnswer", "one that fits nowhere: %v", err)

	_, err = d.Start(ctx, none, space, drivers.Start{Name: slow.Name + "-2", Template: slow.Name, Within: time.Minute})
	check(err == nil, "a second one of a template begins: %v", err)
	time.Sleep(3 * time.Second)
	remove(slow.Name + "-2") // while it starts

	names, err := d.Templates(ctx, none, space)
	slices.Sort(names)
	check(err == nil && slices.Equal(names, []string{ends.Name, full.Name, large.Name, never.Name, slow.Name}), "the templates: %v %v", names, err)
	all, err := d.Sandboxes(ctx, none, space)
	check(err == nil, "the sandboxes: %v %v", all, err)
	for _, s := range all {
		remove(s.Name)
	}
	for _, n := range names {
		err := d.RemoveTemplate(ctx, none, space, n)
		check(err == nil, "%s goes: %v", n, err)
	}
	all, err = d.Sandboxes(ctx, none, space)
	names, _ = d.Templates(ctx, none, space)
	check(err == nil && len(all)+len(names) == 0, "nothing is left: %v %v", all, names)
}
