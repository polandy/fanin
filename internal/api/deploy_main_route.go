package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/deploy"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// ErrSelfDeployOff is what a MainChecker answers when the config has no self_deploy; the route says 404.
var ErrSelfDeployOff = errors.New("self-deploy is off: set self_deploy in fanin.yaml")

func init() { RegisterBuiltin(registerDeployMain) }

// registerDeployMain adds GET /api/v1/deploy/main: the main head of the self-deploy project, the CI state of that
// commit and whether the deployed commit is behind it (SCENARIOS DP-20).
func registerDeployMain(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/deploy/main", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.MainChecks == nil {
				WriteError(w, http.StatusNotFound, wire.CodeNotFound, ErrSelfDeployOff.Error())
				return
			}
			var rec deploy.State
			if s.cfg.StateDir != "" {
				var err error
				if rec, err = deploy.Read(s.cfg.StateDir); err != nil {
					WriteError(w, http.StatusInternalServerError, wire.CodeInternal, err.Error())
					return
				}
			}
			project, head, err := s.cfg.MainChecks(r.Context())
			if errors.Is(err, ErrSelfDeployOff) {
				WriteError(w, http.StatusNotFound, wire.CodeNotFound, err.Error())
				return
			}
			if err != nil {
				WriteError(w, http.StatusBadGateway, wire.CodeDeliveryFailed,
					"read the main head of "+project+": "+err.Error()+"; check the forge token and reachability")
				return
			}
			ci, failing := mainCI(head.Checks)
			WriteJSON(w, http.StatusOK, wire.DeployMain{Project: project, Head: head.SHA, Title: head.Title, CI: ci,
				Failing: failing, Deployed: rec.Deployed, Behind: !deploy.Same(rec.Deployed, head.SHA)})
		})
	}})
}

// mainCI judges the newest result of each check: red when one failed, pending while one runs or was cancelled, green when every
// one passed or was skipped and one passed, else unknown (nothing reported).
func mainCI(checks []forge.Check) (state string, failing []string) {
	failing = []string{}
	pending, passed := false, false
	for _, c := range forge.LatestPerCheck(checks) {
		switch c.State {
		case forge.CheckFailure:
			failing = append(failing, c.Name)
		case forge.CheckPending, forge.CheckCancelled:
			pending = true
		case forge.CheckSuccess:
			passed = true
		case forge.CheckSkipped:
		}
	}
	switch {
	case len(failing) > 0:
		return wire.CIRed, failing
	case pending:
		return wire.CIPending, failing
	case passed:
		return wire.CIGreen, failing
	}
	return wire.CIUnknown, failing
}

// deployWaiter is the source read of the wait a self-deploy is in now; a source without it shows no wait.
type deployWaiter interface {
	CurrentDeployWait(ctx context.Context) (model.Event, error)
}

// deployWaitOf reads the wait the self-deploy is in now (SCENARIOS DP-32); nil when it waits on nothing.
func deployWaitOf(ctx context.Context, src Source) (*wire.DeployWait, error) {
	dw, ok := src.(deployWaiter)
	if !ok {
		return nil, nil
	}
	w, err := dw.CurrentDeployWait(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the deploy wait: %w", err)
	}
	return &wire.DeployWait{Reason: w.Attrs[model.AttrReason], Detail: w.Detail, At: w.At}, nil
}
