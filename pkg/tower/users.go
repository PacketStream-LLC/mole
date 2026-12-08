package tower

// Local account administration, for a provider that owns its user records. The
// routes are always registered, since the OpenAPI document is built from a
// zero-value Server, and answer 501 when the provider cannot administer users. They
// require Principal.Admin.

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/PacketStream-LLC/mole/pkg/auth"
	"github.com/PacketStream-LLC/mole/pkg/auth/local"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerUserRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "list-users",
		Method:      http.MethodGet,
		Path:        "/v1/users",
		Summary:     "List local accounts",
		Tags:        []string{"users"},
	}, s.handleListUsers)

	huma.Register(api, huma.Operation{
		OperationID: "create-user",
		Method:      http.MethodPost,
		Path:        "/v1/users",
		Summary:     "Create a local account",
		Tags:        []string{"users"},
	}, s.handleCreateUser)

	huma.Register(api, huma.Operation{
		OperationID: "delete-user",
		Method:      http.MethodDelete,
		Path:        "/v1/users/{id}",
		Summary:     "Delete a local account",
		Tags:        []string{"users"},
	}, s.handleDeleteUser)

	huma.Register(api, huma.Operation{
		OperationID: "set-user-password",
		Method:      http.MethodPut,
		Path:        "/v1/users/{id}/password",
		Summary:     "Replace a local account's password and end its sessions",
		Tags:        []string{"users"},
	}, s.handleSetUserPassword)

	huma.Register(api, huma.Operation{
		OperationID: "set-user-admin",
		Method:      http.MethodPut,
		Path:        "/v1/users/{id}/admin",
		Summary:     "Grant or revoke admin on a local account",
		Tags:        []string{"users"},
	}, s.handleSetUserAdmin)
}

func (s *Server) userAdmin() (auth.UserAdministrator, error) {
	ua, ok := s.provider.(auth.UserAdministrator)
	if !ok {
		return nil, huma.Error501NotImplemented(
			"this tower does not manage its own accounts; users are administered by the identity provider")
	}
	return ua, nil
}

// requireAccountAdmin answers 403, not the 404 the resource endpoints use: the
// endpoint itself is not a secret.
func (s *Server) requireAccountAdmin(ctx context.Context) (auth.UserAdministrator, error) {
	ua, err := s.userAdmin()
	if err != nil {
		return nil, err
	}
	if !principalFromContext(ctx).Admin {
		return nil, huma.Error403Forbidden("administering accounts requires an admin account")
	}
	return ua, nil
}

func userError(action string, err error) error {
	switch {
	case errors.Is(err, local.ErrUserNotFound):
		return huma.Error404NotFound("no such user")
	case errors.Is(err, local.ErrLastAdmin):
		// 409: the request is well formed, but the instance's state forbids it.
		return huma.Error409Conflict("cannot remove the last admin account")
	}
	return huma.Error500InternalServerError(action, err)
}

func userInfo(a auth.AccountInfo) protocol.UserInfo {
	return protocol.UserInfo{
		ID:        a.ID,
		Username:  a.Username,
		Admin:     a.Admin,
		CreatedAt: a.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt: a.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

// --- list users ---

type listUsersOutput struct {
	Body protocol.ListUsersResponse
}

func (s *Server) handleListUsers(ctx context.Context, _ *struct{}) (*listUsersOutput, error) {
	ua, err := s.requireAccountAdmin(ctx)
	if err != nil {
		return nil, err
	}
	accounts, err := ua.ListAccounts(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("list users", err)
	}
	out := &listUsersOutput{Body: protocol.ListUsersResponse{Users: make([]protocol.UserInfo, 0, len(accounts))}}
	for _, a := range accounts {
		out.Body.Users = append(out.Body.Users, userInfo(a))
	}
	return out, nil
}

// --- create user ---

type createUserInput struct {
	Body protocol.CreateUserRequest
}

type createUserOutput struct {
	Status int
	Body   protocol.UserInfo
}

func (s *Server) handleCreateUser(ctx context.Context, in *createUserInput) (*createUserOutput, error) {
	ua, err := s.requireAccountAdmin(ctx)
	if err != nil {
		return nil, err
	}
	account, err := ua.CreateAccount(ctx, in.Body.Username, in.Body.Password, in.Body.Admin)
	if err != nil {
		// A duplicate username or rejected password is the caller's mistake, and the
		// provider's message says which.
		return nil, huma.Error400BadRequest(err.Error())
	}
	return &createUserOutput{Status: http.StatusCreated, Body: userInfo(account)}, nil
}

// --- delete user ---

type deleteUserInput struct {
	ID string `path:"id" doc:"User id"`
}

type deleteUserOutput struct {
	Status int
}

func (s *Server) handleDeleteUser(ctx context.Context, in *deleteUserInput) (*deleteUserOutput, error) {
	ua, err := s.requireAccountAdmin(ctx)
	if err != nil {
		return nil, err
	}
	// Self-deletion would strand the caller mid-session.
	if in.ID == principalFromContext(ctx).UserID {
		return nil, huma.Error409Conflict("cannot delete the account you are signed in as")
	}
	if err := ua.DeleteAccount(ctx, in.ID); err != nil {
		return nil, userError("delete user", err)
	}
	s.hub.disconnectUser(in.ID)
	return &deleteUserOutput{Status: http.StatusNoContent}, nil
}

// --- set password ---

type setUserPasswordInput struct {
	ID   string `path:"id" doc:"User id"`
	Body protocol.SetUserPasswordRequest
}

type setUserPasswordOutput struct {
	Status int
}

func (s *Server) handleSetUserPassword(ctx context.Context, in *setUserPasswordInput) (*setUserPasswordOutput, error) {
	ua, err := s.requireAccountAdmin(ctx)
	if err != nil {
		return nil, err
	}
	if err := ua.SetAccountPassword(ctx, in.ID, in.Body.Password); err != nil {
		if errors.Is(err, local.ErrUserNotFound) {
			return nil, huma.Error404NotFound("no such user")
		}
		return nil, huma.Error400BadRequest(err.Error())
	}
	return &setUserPasswordOutput{Status: http.StatusNoContent}, nil
}

// --- set admin ---

type setUserAdminInput struct {
	ID   string `path:"id" doc:"User id"`
	Body protocol.SetUserAdminRequest
}

type setUserAdminOutput struct {
	Status int
}

func (s *Server) handleSetUserAdmin(ctx context.Context, in *setUserAdminInput) (*setUserAdminOutput, error) {
	ua, err := s.requireAccountAdmin(ctx)
	if err != nil {
		return nil, err
	}
	// Self-demotion would revoke the caller's own ability to undo it.
	if in.ID == principalFromContext(ctx).UserID && !in.Body.Admin {
		return nil, huma.Error409Conflict("cannot revoke admin from the account you are signed in as")
	}
	if err := ua.SetAccountAdmin(ctx, in.ID, in.Body.Admin); err != nil {
		return nil, userError("set user admin", err)
	}
	if !in.Body.Admin {
		s.hub.disconnectUser(in.ID)
	}
	return &setUserAdminOutput{Status: http.StatusNoContent}, nil
}
