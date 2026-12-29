package fsaccess

import (
	"context"

	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// The codes of the issues that validating a path reports.
const (
	IssueNotFound                   = "NOT_FOUND"
	IssueNotADirectory              = "NOT_A_DIRECTORY"
	IssueNotReadable                = "NOT_READABLE"
	IssueNotWritable                = "NOT_WRITABLE"
	IssueNestedUnderLibrary         = "NESTED_UNDER_LIBRARY"
	IssueContainsLibrary            = "CONTAINS_LIBRARY"
	IssueNestedUnderStorageLocation = "NESTED_UNDER_STORAGE_LOCATION"
	IssueContainsStorageLocation    = "CONTAINS_STORAGE_LOCATION"
	IssueAlreadyStorageLocation     = "ALREADY_STORAGE_LOCATION"
	IssueOverlapsStorageLocation    = "OVERLAPS_STORAGE_LOCATION"
)

// Purpose is what a path is to be used for.
type Purpose = fractalv1.ValidateFilesystemPathRequest_Purpose

// Report is what inspecting a path finds.
type Report struct {
	Canonical string
	Response  *fractalv1.ValidateFilesystemPathResponse
}

// Issue returns the issue with the code, or nil.
func (r Report) Issue(code string) *fractalv1.ValidateFilesystemPathResponse_Issue {
	for _, i := range r.Response.GetIssues() {
		if i.Code == code {
			return i
		}
	}
	return nil
}

// Validate reports whether path suits the purpose (spec section 7.9). Nothing
// is written.
func (f *FS) Validate(ctx context.Context, path string, purpose Purpose) (*fractalv1.ValidateFilesystemPathResponse, error) {
	if err := CheckPath("path", path); err != nil {
		return nil, err
	}
	switch purpose {
	case fractalv1.ValidateFilesystemPathRequest_LIBRARY,
		fractalv1.ValidateFilesystemPathRequest_STORAGE_LOCATION,
		fractalv1.ValidateFilesystemPathRequest_IMAGE_CACHE:
	default:
		return nil, apierr.InvalidField("purpose", "is required: LIBRARY, STORAGE_LOCATION or IMAGE_CACHE")
	}
	out, err := Request(ctx, f, "validate\x00"+purpose.String()+"\x00"+path, func(ctx context.Context) (Report, error) {
		return f.Inspect(ctx, "path", path, purpose, "")
	})
	if err != nil {
		return nil, err
	}
	return proto.CloneOf(out.Response), nil
}

// Inspect is Validate without a bound of its own, for a caller that runs it
// inside Request. field names the path in errors, and the storage location
// except, if any, is not compared with.
func (f *FS) Inspect(ctx context.Context, field, path string, purpose Purpose, except string) (Report, error) {
	if err := CheckPath(field, path); err != nil {
		return Report{}, err
	}
	rs, err := f.resolveRoots(ctx)
	if err != nil {
		return Report{}, err
	}
	res, err := f.resolve(ctx, rs, field, path)
	if err != nil {
		return Report{}, err
	}
	resp := &fractalv1.ValidateFilesystemPathResponse{Suitability: fractalv1.ValidateFilesystemPathResponse_OK}
	problem := func(code, message string) {
		addIssue(resp, code, fractalv1.ValidateFilesystemPathResponse_ERROR, message)
	}
	writes := purpose != fractalv1.ValidateFilesystemPathRequest_LIBRARY
	switch {
	case res.info == nil && res.denied:
		problem(IssueNotReadable, "the server cannot search a directory on the way to the path")
	case res.info == nil:
		problem(IssueNotFound, "the path does not exist")
	default:
		resp.Exists, resp.IsDirectory = true, res.info.IsDir()
		resp.Readable, resp.Writable = access(res.path, res.info.IsDir())
		switch {
		case !resp.IsDirectory:
			problem(IssueNotADirectory, "the path is not a directory")
		default:
			if !resp.Readable {
				problem(IssueNotReadable, "the server cannot read the directory")
			}
			if writes && !resp.Writable {
				problem(IssueNotWritable, "the server cannot write to the directory")
			}
		}
		// Left at zero where the filesystem cannot say.
		if total, available, err := DiskUsage(res.path); err == nil {
			resp.TotalBytes, resp.AvailableBytes = total, available
		}
	}
	// Whether or not the path exists yet.
	if err := f.overlaps(ctx, resp, res.path, purpose, except); err != nil {
		return Report{}, err
	}
	return Report{Canonical: res.path, Response: resp}, nil
}

// addIssue adds an issue, once per code, and raises the suitability to it.
func addIssue(resp *fractalv1.ValidateFilesystemPathResponse, code string,
	severity fractalv1.ValidateFilesystemPathResponse_Suitability, message string,
) {
	for _, i := range resp.Issues {
		if i.Code == code {
			return
		}
	}
	resp.Issues = append(resp.Issues, &fractalv1.ValidateFilesystemPathResponse_Issue{Code: code, Severity: severity, Message: message})
	resp.Suitability = max(resp.Suitability, severity)
}
