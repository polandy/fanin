package model

import "testing"

// see SCENARIOS LD-9: a host_load event carries the host, its states and what decided.
func TestLD9HostLoadAttrs(t *testing.T) {
	good := Attrs{AttrHost: "host-a", AttrLoadWas: string(HostLoadRoom), AttrLoadState: string(HostLoadFull),
		AttrMeasure: string(HostMeasureLoad), AttrValue: "1.2", AttrLimit: "1"}
	if err := good.Validate(EventHostLoad); err != nil {
		t.Errorf("attrs %v: %v", good, err)
	}
	for key, value := range map[string]string{AttrLoadWas: "busy", AttrLoadState: "", AttrMeasure: "heat", AttrHostState: "up"} {
		bad := Attrs{AttrHost: "host-a", key: value}
		if err := bad.Validate(EventHostLoad); err == nil {
			t.Errorf("attrs %v were accepted", bad)
		}
	}
}
