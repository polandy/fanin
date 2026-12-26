package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/hosthealth"
	"github.com/polandy/fanin/internal/hostload"
)

type fakeLoad struct{ disks []string }

func (f *fakeLoad) Read(_ context.Context, disks []string) hostload.Reading {
	f.disks = disks
	cores, load, mem := 8, 1.25, uint64(2048)
	r := hostload.Reading{OS: "linux", Arch: "amd64", Cores: &cores, Load1: &load, MemoryAvailable: &mem,
		CPU: &hostload.CPU{Busy: 3, Total: 9}}
	for _, d := range disks {
		r.Disks = append(r.Disks, hostload.Disk{Path: d, Free: 1, Total: 2})
	}
	return r
}

func TestLD11HostProbeGolden(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(srv.Close)
	fake := &fakeLoad{}
	old := hostReader
	hostReader = func() hostload.Reader { return fake }
	t.Cleanup(func() { hostReader = old })

	code, out, errOut := runArgsIn(t, "", hosthealth.Command, "--url", srv.URL, "--disk", "/srv/work", "--disk", "/srv/a b")
	if code != cli.ExitOK {
		t.Fatalf("exit %d, stderr %s", code, errOut)
	}
	if d := cmp.Diff([]string{"/srv/work", "/srv/a b"}, fake.disks); d != "" {
		t.Errorf("disks (-want +got):\n%s", d)
	}
	want, err := os.ReadFile("testdata/host-probe.golden")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Replace(out, `"version":"`+hosthealth.BuildVersion()+`"`, `"version":"VERSION"`, 1)
	if d := cmp.Diff(string(want), got); d != "" {
		t.Errorf("host-probe (-want +got):\n%s", d)
	}
	if code, _, _ := runArgsIn(t, "", hosthealth.Command, "--url", srv.URL, "--disk", ""); code != cli.ExitUsage {
		t.Errorf("an empty --disk = exit %d, want the usage error", code)
	}
}

func TestLD11HostProbeWithADiskThatCannotBeMeasured(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(srv.Close)
	code, out, errOut := runArgsIn(t, "", hosthealth.Command, "--url", srv.URL, "--disk", "/dev/null/not-a-dir")
	if code != cli.ExitOK {
		t.Fatalf("exit %d, stderr %s", code, errOut)
	}
	if strings.Contains(out, `"disks"`) || !strings.Contains(out, `"load":{"os":`) {
		t.Errorf("answer = %s, want a load without a disk", out)
	}
}
