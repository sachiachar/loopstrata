package serve

import "testing"

func TestThePlaces(t *testing.T) {
	l := newLimits(Settings{PerSandbox: 2, PerReplica: 6, Memory: 10})
	take := func(org, sandbox string, several, want bool) func() {
		t.Helper()
		done := l.take(org, sandbox, several)
		if (done != nil) != want {
			t.Fatalf("%s %s: %t", org, sandbox, done != nil)
		}
		return done
	}
	first := take("a", "a/1", true, true)
	take("a", "a/1", true, true)
	take("a", "a/1", true, false) // the sandbox has its two
	take("a", "a/2", true, true)
	take("a", "a/3", true, false)  // the Org has half
	take("a", "a/3", false, true)  // with only one Org, it can have all
	take("b", "b/1", true, true)   // another Org isn't in its way
	take("b", "b/2", true, true)   // six
	take("b", "b/3", true, false)  // the replica is full
	take("c", "c/1", false, false) // for all
	first()
	first() // gives nothing back twice
	take("b", "b/3", true, true)
	take("c", "c/1", true, false)
}

func TestTheMemory(t *testing.T) {
	l := newLimits(Settings{Memory: 10})
	done := l.hold(6)
	if done == nil || l.hold(5) != nil || l.hold(4) == nil {
		t.Error("the memory isn't counted")
	}
	done()
	done()
	if l.hold(7) != nil || l.hold(6) == nil {
		t.Error("the memory isn't given back once")
	}
}
