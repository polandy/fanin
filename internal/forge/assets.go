package forge

import (
	"context"
	"errors"
)

// ErrNoAssets is a project whose forge cannot host PR images (SCENARIOS AF-7).
var ErrNoAssets = errors.New("forge: forge hosts no PR images")

// AssetFile is one file to put on an assets branch, at the branch root under Name.
type AssetFile struct {
	Name string
	Data []byte
}

// AssetsRequest adds Files to Branch of Repo in one commit, creating the branch when it is missing.
type AssetsRequest struct {
	Repo    string
	Branch  string
	Message string
	Files   []AssetFile
}

// AssetsResult is the commit an AssetsRequest made and the raw URL of each file, in the order of Files.
type AssetsResult struct {
	Commit string
	URLs   []string
}

// AssetHost is a forge that hosts PR images on a branch of the repo (SCENARIOS AF-6).
type AssetHost interface {
	PushAssets(ctx context.Context, req AssetsRequest) (AssetsResult, error)
}
