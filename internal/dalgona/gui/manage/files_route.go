//go:build gui

package manage

import (
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
)

func (f *Files) openRouteFile(b binding) {
	requested, ok := f.claimRoutePath()
	if !ok {
		return
	}
	p, err := workspaceRoutePath(f.lease.grant, requested)
	if err != nil {
		f.routeErr = err
		return
	}
	if f.holdRouteFile(requested, p) {
		return
	}
	f.startRouteStat(b, requested, p)
}

func (f *Files) claimRoutePath() (string, bool) {
	if f.routePath == "" {
		return "", false
	}
	requested := f.routePath
	f.routePath = ""
	return requested, true
}

func (f *Files) holdRouteFile(requested, p string) bool {
	dirty := f.doc.dirty()
	if f.doc.path == p && (dirty || f.doc.loading) {
		return true
	}
	if dirty {
		f.moving, f.nextRoute = moveRoute, shell.Route{Thread: f.target, Context: requested}
		return true
	}
	return false
}

func (f *Files) routeStatStale(b binding, epoch uint64, ws string) bool {
	return f.doc.epoch != epoch || f.phase != grantOpen || f.lease.link != b.link || f.lease.grant.WorkspaceID != ws
}

func (f *Files) finishRouteStat(b binding, requested string, target rpc.WorkspacePathParams, meta rpc.WorkspaceFileMetadata, err error) {
	if kindOf(err) == rpc.ErrorExpired {
		f.routePath = requested
		f.handleExpiry(err)
	}
	f.statRouteFile(b, target.Path, meta, err)
}

func (f *Files) startRouteStat(b binding, requested, p string) {
	f.doc.reset()
	f.doc.path, f.doc.loading = p, true
	epoch, ws := f.doc.epoch, f.lease.grant.WorkspaceID
	f.work.spawn(func() func() {
		var meta rpc.WorkspaceFileMetadata
		err := f.hub.call(b, metadataDeadline, rpc.MethodWorkspaceStat, rpc.WorkspacePathParams{WorkspaceID: ws, Path: p}, &meta)
		return func() {
			if f.routeStatStale(b, epoch, ws) {
				return
			}
			f.finishRouteStat(b, requested, rpc.WorkspacePathParams{WorkspaceID: ws, Path: p}, meta, err)
		}
	})
}

func (f *Files) statRouteFile(b binding, p string, meta rpc.WorkspaceFileMetadata, err error) {
	if err != nil {
		f.doc.loading, f.doc.err = false, err
		return
	}
	if meta.Kind == "directory" {
		f.doc.loading, f.doc.err = false, fmt.Errorf("%q is a folder, not a file", p)
		return
	}
	dir := path.Dir(p)
	if dir == "." {
		dir = ""
	}
	if dir != f.dir {
		f.list(b, dir, "")
	}
	f.doc.load(f, b, p, meta)
}

func slashRoutePaths(g rpc.WorkspaceGrant, p string) (string, string) {
	if g.PathStyle != "windows" {
		return g.Root, p
	}
	return strings.ReplaceAll(g.Root, `\`, "/"), strings.ReplaceAll(p, `\`, "/")
}

func cutWorkspaceRoot(root, p string) (string, bool) {
	rel, ok := strings.CutPrefix(p, strings.TrimRight(root, "/"))
	if root == "" || !ok || !strings.HasPrefix(rel, "/") {
		return "", false
	}
	return rel[1:], true
}

func validWorkspaceRel(p string) bool {
	if p == "." || len(p) > pathLimitBytes || strings.IndexByte(p, 0) >= 0 || workspaceDrivePath(p) {
		return false
	}
	return fs.ValidPath(p)
}

func workspaceRoutePath(g rpc.WorkspaceGrant, p string) (string, error) {
	root, p := slashRoutePaths(g, p)
	if path.IsAbs(p) || workspaceDrivePath(p) {
		rel, ok := cutWorkspaceRoot(root, p)
		if !ok {
			return "", fmt.Errorf("the requested file %q is outside the granted workspace %q", p, g.Root)
		}
		p = rel
	}
	if !validWorkspaceRel(p) {
		return "", fmt.Errorf("the requested path %q does not name a workspace file", p)
	}
	return p, nil
}

func workspaceDrivePath(p string) bool {
	return len(p) >= 2 && p[1] == ':' && p[0]|0x20 >= 'a' && p[0]|0x20 <= 'z'
}
