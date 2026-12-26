package hostload

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestLD5ReadingWithoutMemoryAvailable(t *testing.T) {
	got, err := Decode([]byte(`{"os":"linux","arch":"amd64","memory_total":8}`))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := Reading{OS: "linux", Arch: "amd64", MemoryTotal: ptr(uint64(8))}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("reading (-want +got):\n%s", d)
	}
}

func TestLD5ALoadThatIsNotTheReadingGivesNoFields(t *testing.T) {
	cases := []struct{ name, in string }{
		{"a_string", `"busy"`},
		{"null", `null`},
		{"an_empty_object", `{}`},
		{"no_arch", `{"os":"linux"}`},
		{"an_unknown_field", `{"os":"linux","arch":"amd64","load5":1}`},
		{"a_negative_counter", `{"os":"linux","arch":"amd64","swap_out":-1}`},
		{"a_counter_that_is_a_string", `{"os":"linux","arch":"amd64","swap_out":"1"}`},
		{"a_negative_load", `{"os":"linux","arch":"amd64","load1":-1}`},
		{"no_cores_at_all", `{"os":"linux","arch":"amd64","cores":0}`},
		{"an_unknown_pressure", `{"os":"darwin","arch":"arm64","memory_pressure":"high"}`},
		{"busy_above_total", `{"os":"linux","arch":"amd64","cpu":{"busy":2,"total":1}}`},
		{"a_disk_without_a_path", `{"os":"linux","arch":"amd64","disks":[{"free":1,"total":2}]}`},
		{"more_than_one_value", `{"os":"linux","arch":"amd64"} {}`},
	}
	for _, c := range cases {
		t.Run("LD-5_"+c.name, func(t *testing.T) {
			got, err := Decode([]byte(c.in))
			if !errors.Is(err, ErrReading) {
				t.Errorf("err = %v, want ErrReading", err)
			}
			if d := cmp.Diff(Reading{}, got); d != "" {
				t.Errorf("reading (-want +got):\n%s", d)
			}
		})
	}
}

func TestLD5AReadingSurvivesTheWire(t *testing.T) {
	want := readDarwin(darwinSource(), diskA)
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(raw)
	if err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("reading (-want +got):\n%s", d)
	}
}
