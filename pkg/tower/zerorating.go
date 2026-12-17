package tower

// Zero-rating: an admin exempts the relayed traffic of a client, a server or a user from
// its owner's relay budgets. The owner of a tunnel is who pays for relayed traffic,
// whoever consumes it, so a service that reaches its users' tunnels for them would
// otherwise bill them for its own use.

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/PacketStream-LLC/mole/internal/logs"
	"github.com/PacketStream-LLC/mole/internal/model"
	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/danielgtaylor/huma/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// zeroRated reports whether a relayed session about to be brokered is exempt: a rule
// names the consumer, the exporting client, a server carrying the session, or the account
// either end is signed in with. The answer is given to the servers and holds for the
// session's whole life, so a rule changes new sessions only. A rule that cannot be read
// does not apply.
func (s *Server) zeroRated(ctx context.Context, consumer *rpcConn, exporterID string, carriers ...string) bool {
	clients, servers := []string{exporterID}, carriers
	if consumer.role == protocol.RoleServer {
		servers = append(servers, consumer.id)
	} else {
		clients = append(clients, consumer.id)
	}
	// Nobody is signed in as the empty user, and no rule can name it.
	users := []string{consumer.userID}
	if exporter, ok := s.hub.client(exporterID); ok {
		users = append(users, exporter.userID)
	}
	var n int64
	err := s.db.WithContext(ctx).Model(&model.ZeroRating{}).
		Where("(kind = ? AND subject_id IN ?) OR (kind = ? AND subject_id IN ?) OR (kind = ? AND subject_id IN ?)",
			protocol.ZeroRatingClient, clients, protocol.ZeroRatingServer, servers, protocol.ZeroRatingUser, users).
		Count(&n).Error
	if err != nil {
		logs.Warnf("zero-rating: reading the rules failed, rating the session as usual: %v", err)
	}
	return n > 0
}

// zeroRatedIDs returns the ids of one kind that have a rule.
func (s *Server) zeroRatedIDs(ctx context.Context, kind string) (map[string]bool, error) {
	var ids []string
	if err := s.db.WithContext(ctx).Model(&model.ZeroRating{}).Where("kind = ?", kind).
		Pluck("subject_id", &ids).Error; err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

func deleteZeroRating(tx *gorm.DB, kind, id string) error {
	return tx.Where("kind = ? AND subject_id = ?", kind, id).Delete(&model.ZeroRating{}).Error
}

func (s *Server) registerZeroRatingRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "list-zero-ratings",
		Method:      http.MethodGet,
		Path:        "/v1/zero-ratings",
		Summary:     "List who is exempt from relay billing (admin)",
		Tags:        []string{"management"},
	}, s.handleListZeroRatings)

	huma.Register(api, huma.Operation{
		OperationID: "set-zero-rating",
		Method:      http.MethodPut,
		Path:        "/v1/zero-ratings",
		Summary:     "Exempt a client, server or user from relay billing (admin)",
		Description: "Relayed sessions brokered from now on that involve it are neither counted against the " +
			"tunnel owner's relay quota nor refused when that quota is used up. A client covers what it " +
			"consumes and exports; a server what it carries and consumes; a user every agent signed in " +
			"with that account, consuming or exporting. Sessions already open keep their rating. " +
			"Setting it again replaces the note.",
		Tags: []string{"management"},
	}, s.handleSetZeroRating)

	huma.Register(api, huma.Operation{
		OperationID: "delete-zero-rating",
		Method:      http.MethodDelete,
		Path:        "/v1/zero-ratings",
		Summary:     "Bill relayed traffic of a client, server or user again (admin)",
		Tags:        []string{"management"},
	}, s.handleDeleteZeroRating)
}

func zeroRatingInfo(r model.ZeroRating, name string) protocol.ZeroRatingInfo {
	return protocol.ZeroRatingInfo{
		Kind: r.Kind, ID: r.SubjectID, Name: name, Note: r.Note, CreatedBy: r.CreatedBy,
		CreatedAt: r.CreatedAt.UTC().Format(time.RFC3339),
	}
}

type listZeroRatingsOutput struct {
	Body protocol.ListZeroRatingsResponse
}

func (s *Server) handleListZeroRatings(ctx context.Context, _ *struct{}) (*listZeroRatingsOutput, error) {
	if !principalFromContext(ctx).Admin {
		return nil, huma.Error403Forbidden("zero-rating requires an admin credential")
	}
	var rows []model.ZeroRating
	if err := s.db.WithContext(ctx).Order("kind, created_at").Find(&rows).Error; err != nil {
		return nil, huma.Error500InternalServerError("list zero ratings", err)
	}
	names := map[[2]string]string{}
	for kind, table := range map[string]any{
		protocol.ZeroRatingClient: &model.Client{}, protocol.ZeroRatingServer: &model.Server{},
	} {
		var named []struct{ ID, Name string }
		if err := s.db.WithContext(ctx).Model(table).Select("id", "name").
			Where("id IN (?)", s.db.Model(&model.ZeroRating{}).Select("subject_id").Where("kind = ?", kind)).
			Find(&named).Error; err != nil {
			return nil, huma.Error500InternalServerError("name zero ratings", err)
		}
		for _, n := range named {
			names[[2]string{kind, n.ID}] = n.Name
		}
	}
	out := protocol.ListZeroRatingsResponse{ZeroRatings: make([]protocol.ZeroRatingInfo, 0, len(rows))}
	for _, r := range rows {
		out.ZeroRatings = append(out.ZeroRatings, zeroRatingInfo(r, names[[2]string{r.Kind, r.SubjectID}]))
	}
	return &listZeroRatingsOutput{Body: out}, nil
}

type setZeroRatingInput struct {
	Body protocol.SetZeroRatingRequest
}

type setZeroRatingOutput struct {
	Body protocol.ZeroRatingInfo
}

func (s *Server) handleSetZeroRating(ctx context.Context, in *setZeroRatingInput) (*setZeroRatingOutput, error) {
	p := principalFromContext(ctx)
	if !p.Admin {
		return nil, huma.Error403Forbidden("zero-rating requires an admin credential")
	}
	id := strings.TrimSpace(in.Body.ID)
	if id == "" {
		return nil, huma.Error422UnprocessableEntity("an id is required")
	}
	// A user is known to the auth provider only, so just the other two can be checked.
	var name string
	var table any
	switch in.Body.Kind {
	case protocol.ZeroRatingClient:
		table = &model.Client{}
	case protocol.ZeroRatingServer:
		table = &model.Server{}
	case protocol.ZeroRatingUser:
	default:
		return nil, huma.Error422UnprocessableEntity("kind must be client, server or user")
	}
	if table != nil {
		var found []string
		if err := s.db.WithContext(ctx).Model(table).Where("id = ?", id).Pluck("name", &found).Error; err != nil {
			return nil, huma.Error500InternalServerError("load "+in.Body.Kind, err)
		}
		if len(found) == 0 {
			return nil, huma.Error404NotFound("no such " + in.Body.Kind)
		}
		name = found[0]
	}

	row := model.ZeroRating{
		Kind: in.Body.Kind, SubjectID: id, Note: strings.TrimSpace(in.Body.Note), CreatedBy: p.UserID, CreatedAt: time.Now().UTC(),
	}
	if err := s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "kind"}, {Name: "subject_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"note"}),
	}).Create(&row).Error; err != nil {
		return nil, huma.Error500InternalServerError("persist zero rating", err)
	}
	if err := s.db.WithContext(ctx).Where("kind = ? AND subject_id = ?", row.Kind, id).First(&row).Error; err != nil {
		return nil, huma.Error500InternalServerError("reload zero rating", err)
	}
	// Who stops paying for what is worth a line in the log.
	logs.Warnf("zero-rating: user %q exempted %s %s from relay billing", p.UserID, row.Kind, id)
	return &setZeroRatingOutput{Body: zeroRatingInfo(row, name)}, nil
}

type deleteZeroRatingInput struct {
	Kind string `query:"kind" required:"true" enum:"client,server,user"`
	ID   string `query:"id" required:"true" doc:"The client, server or user id"`
}

func (s *Server) handleDeleteZeroRating(ctx context.Context, in *deleteZeroRatingInput) (*deleteOutput, error) {
	p := principalFromContext(ctx)
	if !p.Admin {
		return nil, huma.Error403Forbidden("zero-rating requires an admin credential")
	}
	if err := deleteZeroRating(s.db.WithContext(ctx), in.Kind, in.ID); err != nil {
		return nil, huma.Error500InternalServerError("delete zero rating", err)
	}
	logs.Warnf("zero-rating: user %q ended the exemption of %s %s from relay billing", p.UserID, in.Kind, in.ID)
	return &deleteOutput{Status: http.StatusNoContent}, nil
}
