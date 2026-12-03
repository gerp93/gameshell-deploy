package scriptrunner

import "testing"

func TestDrainRefusesWhileARunIsInFlight(t *testing.T) {
	t.Cleanup(func() { release("drain-test"); resumeAfterDrain() })

	if err := claim("drain-test"); err != nil {
		t.Fatal(err)
	}
	if Drain() {
		t.Fatal("Drain must refuse while a run is in flight")
	}
	// A refused drain changes nothing: other games can still start.
	if err := claim("drain-other"); err != nil {
		t.Fatalf("a refused Drain must not block new runs: %v", err)
	}
	release("drain-other")

	release("drain-test")
	if !Drain() {
		t.Fatal("Drain must succeed once nothing is running")
	}
	if err := claim("drain-test"); err == nil {
		t.Fatal("no run may start once the service is draining")
	}
}
