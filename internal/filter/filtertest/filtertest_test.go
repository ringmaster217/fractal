package filtertest

import "testing"

func TestSpecExamples(t *testing.T) {
	all := SpecExamples(t, "")
	if len(all) != len(resources) {
		t.Errorf("found %d examples, %d are classified", len(all), len(resources))
	}
	for _, e := range SpecExamples(t, "workers") {
		if e.Resource != "workers" {
			t.Errorf("%q belongs to %s", e.Filter, e.Resource)
		}
	}
}
