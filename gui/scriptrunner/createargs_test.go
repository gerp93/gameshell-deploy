package scriptrunner

import (
	"reflect"
	"testing"
)

func TestCreateArgsPassesTheTargetOverrideOnlyWhenSet(t *testing.T) {
	base := CreateRequest{AppName: "g", Tier: "2", Region: "sfo3", AutoYes: true}
	if got, want := createArgs(base), []string{"g", "--tier=2", "--region=sfo3", "--yes"}; !reflect.DeepEqual(got, want) {
		t.Errorf("no override: %v, want %v", got, want)
	}
	base.Target = "holocron"
	if got, want := createArgs(base), []string{"g", "--tier=2", "--region=sfo3", "--target=holocron", "--yes"}; !reflect.DeepEqual(got, want) {
		t.Errorf("override: %v, want %v", got, want)
	}
}
