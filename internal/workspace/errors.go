package workspace

import "errors"

// ErrProjectNotOpen is returned by every Service method that needs an open project when none is
// open. The bridge maps it to ERR_PROJECT_NOT_OPEN.
var ErrProjectNotOpen = errors.New("workspace: no project is open")

// ErrProjectExists is returned by Service.Create when the target directory already holds
// something (a non-empty directory) or is not a directory at all.
var ErrProjectExists = errors.New("workspace: target directory is not empty")

// ErrInvalidProject is returned by Service.Open when the directory is not a valid Luz Writer
// project (I-02): it is missing or unreadable, it has no project.luz.json, the manifest does not
// decode or fails workspace.ValidateManifest, or a content node has no node file. The cause is
// joined or wrapped with it, so errors.Is(err, fs.ErrNotExist), errors.As(err,
// &workspace.ValidationErrors{}) and errors.Is(err, ErrNodeFileMissing) still work.
//
// ErrNodeFileMissing, the fourth sentinel of the LW-016 contract, is declared in docstore.go
// (LW-015) and reused as is.
var ErrInvalidProject = errors.New("workspace: invalid project")

// ErrLastNodeProtected is returned by Service.DeleteNode when the deletion would leave the tree
// with no content node (I-WS-01, D-08); nothing is changed. It is a sentinel of its own, not a
// validation error: the bridge maps it to ERR_LAST_NODE_PROTECTED.
var ErrLastNodeProtected = errors.New("workspace: cannot delete the last content node")
