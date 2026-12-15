package steps

import (
	"context"
	"slices"
	"testing"
)

func okFunc(context.Context, Input) (Result, error) { return Result{Outcome: OK()}, nil }

// isolateRegistry gives the test an empty registry and restores the package
// registry afterwards, so a test that registers names can run more than once.
func isolateRegistry(t *testing.T) {
	t.Helper()
	mu.Lock()
	saved := registry
	registry = map[string]Func{}
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		registry = saved
		mu.Unlock()
	})
}

func TestRegisterAndLookup(t *testing.T) {
	isolateRegistry(t)
	Register("test_steps.lookup", okFunc)
	Register("test_steps.lookup@2", okFunc)

	for _, name := range []string{"test_steps.lookup", "test_steps.lookup@2"} {
		if _, ok := Lookup(name); !ok {
			t.Errorf("Lookup(%q) found nothing", name)
		}
		if !slices.Contains(Names(), name) {
			t.Errorf("Names() lacks %q", name)
		}
	}
	if _, ok := Lookup("test_steps.absent"); ok {
		t.Error("Lookup found an unregistered built-in")
	}
	if !slices.IsSorted(Names()) {
		t.Error("Names() is not sorted")
	}
}

func TestValidName(t *testing.T) {
	for _, name := range []string{"deliver.commit", "deliver.commit@2", "guard.no_git_moves", "review.next@12", "a.b.c"} {
		if !ValidName(name) {
			t.Errorf("ValidName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"", "commit", "deliver.commit@1", "deliver.commit@0", "deliver.commit@02", "Deliver.commit", "deliver.", ".commit", "deliver.commit@", "deliver-commit.x", "{{name}}.x"} {
		if ValidName(name) {
			t.Errorf("ValidName(%q) = true, want false", name)
		}
	}
}

func TestRegisterRejectsProgrammingErrors(t *testing.T) {
	isolateRegistry(t)
	Register("test_steps.twice", okFunc)
	for name, register := range map[string]func(){
		"duplicate name": func() { Register("test_steps.twice", okFunc) },
		"invalid name":   func() { Register("not-versioned", okFunc) },
		"nil function":   func() { Register("test_steps.nil", nil) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("Register did not panic")
				}
			}()
			register()
		})
	}
}

func TestOutcomeConstructors(t *testing.T) {
	if o := Failed("r", "n"); o.Status != StatusFailed || o.Reason != "r" || o.Next != "n" {
		t.Errorf("Failed() = %+v", o)
	}
	if o := Blocked("r", "n"); o.Status != StatusBlocked || o.Reason != "r" || o.Next != "n" || o.ParkKind != "" {
		t.Errorf("Blocked() = %+v", o)
	}
	if o := OK(); o.Status != StatusOK {
		t.Errorf("OK() = %+v", o)
	}
}
