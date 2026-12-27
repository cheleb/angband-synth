package api

import (
	"context"
	"slices"
	"strings"

	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// Choosing a repository (plans/granted-organizations.md, step D): the names an organization has, and whether the
// caller may use one. Both are to say so early: a start and a declaration check again.

// ListOwnerRepositories are the repositories the App reaches in an organization the caller works in. Private ones too,
// whatever the caller's own access: the admin who granted the organization vouches for them (decision 2).
func (s *Server) ListOwnerRepositories(ctx context.Context, req gen.ListOwnerRepositoriesRequestObject) (gen.ListOwnerRepositoriesResponseObject, error) {
	if err := s.canDeclare(); err != nil {
		return nil, err
	}
	if _, _, err := agent.ParseRepo(req.Owner + "/any"); err != nil {
		return nil, invalid("%q isn't an organization's login", req.Owner)
	}
	via, err := s.reachable(ctx, req.Owner)
	if err != nil {
		return nil, err
	}
	full, err := s.Repositories.GitHub.Reached(ctx, via, req.Owner)
	if err != nil {
		return nil, s.notAsked(ctx, req.Owner, err)
	}
	out := gen.ListOwnerRepositories200JSONResponse{Repositories: []string{}}
	for _, f := range full {
		if _, repo, err := agent.ParseRepo(f); err == nil { // not one no agent can work on, such as .github
			out.Repositories = append(out.Repositories, repo)
		}
	}
	slices.SortFunc(out.Repositories, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	return out, nil
}

// RepositoryAccess answers what a start or a declaration would say about the caller's access to a repository, with the
// code that says it there.
func (s *Server) RepositoryAccess(ctx context.Context, req gen.RepositoryAccessRequestObject) (gen.RepositoryAccessResponseObject, error) {
	full := req.Owner + "/" + req.Repo
	if _, _, err := agent.ParseRepo(full); err != nil {
		return nil, err
	}
	switch req.Params.Use {
	case gen.RepositoryAccessParamsUseAgent:
		var profile string
		if req.Params.Profile != nil {
			profile = *req.Params.Profile
		}
		owner, repo, err := s.upAccess(ctx, req.Owner, req.Repo, profile)
		if err != nil {
			return nil, err
		}
		return gen.RepositoryAccess200JSONResponse{Repository: owner + "/" + repo}, nil
	case gen.RepositoryAccessParamsUseDeclaration:
		if err := s.canDeclare(); err != nil {
			return nil, err
		}
		if err := nameable(full); err != nil {
			return nil, err
		}
		full, err := s.declarable(ctx, full)
		if err != nil {
			return nil, err
		}
		return gen.RepositoryAccess200JSONResponse{Repository: full}, nil
	}
	return nil, invalid("use %q: agent or declaration", req.Params.Use)
}
