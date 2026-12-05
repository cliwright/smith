package projecttype

import (
	"testing"
)

// Prefixed namespaces every target and depends_on entry while identity,
// params, environment, and working_dir pass through — and the input type is
// not mutated.
func TestPrefixed(t *testing.T) {
	in := mkComposeType("mock/cliff", 1,
		[]string{"build", "release"},
		map[string]string{"version": "0.1.0"},
		map[string]string{"CLIFF": "1"},
		map[string][]string{"release": {"build"}},
		WorkingDirRepo)

	out := Prefixed(in, "changelog")

	for _, want := range []string{"changelog.build", "changelog.release"} {
		if _, ok := out.Targets[want]; !ok {
			t.Errorf("prefixed targets = %v, want %q", out.Targets, want)
		}
	}
	if _, ok := in.Targets["build"]; !ok {
		t.Errorf("input mutated: targets = %v", in.Targets)
	}
	deps, ok := out.DependsOn["changelog.release"]
	if !ok || len(deps) != 1 || deps[0] != "changelog.build" {
		t.Errorf("prefixed depends_on = %v, want changelog.release <- [changelog.build]", out.DependsOn)
	}
	if _, ok := in.DependsOn["release"]; !ok {
		t.Errorf("input mutated: depends_on = %v", in.DependsOn)
	}
	if out.Name != "mock/cliff" || out.Version != 1 {
		t.Errorf("identity = %s@%d, want mock/cliff@1", out.Name, out.Version)
	}
	if out.Params["version"].Default != "0.1.0" || out.Environment["CLIFF"] != "1" || out.WorkingDir != WorkingDirRepo {
		t.Errorf("params/environment/working_dir must pass through: %+v", out)
	}
	if out.Targets["changelog.build"].Steps[0] != "echo build" {
		t.Errorf("steps must pass through: %+v", out.Targets["changelog.build"])
	}
}
