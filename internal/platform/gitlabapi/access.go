package gitlabapi

import "context"

// Access levels of project and group members.
const (
	NoAccess         = 0
	MinimalAccess    = 5
	GuestAccess      = 10
	PlannerAccess    = 15
	ReporterAccess   = 20
	DeveloperAccess  = 30
	MaintainerAccess = 40
	OwnerAccess      = 50
)

// PersonalAccessToken describes the token a request is sent with.
// ExpiresAt is a date ("2026-12-31"), "" for a token that does not expire.
type PersonalAccessToken struct {
	ID        int      `json:"id"`
	Name      string   `json:"name"`
	Active    bool     `json:"active"`
	Revoked   bool     `json:"revoked"`
	Scopes    []string `json:"scopes"`
	ExpiresAt string   `json:"expires_at"`
}

type MemberAccess struct {
	AccessLevel int `json:"access_level"`
}

// ProjectPermissions are the requesting user's memberships; nil for none.
type ProjectPermissions struct {
	ProjectAccess *MemberAccess `json:"project_access"`
	GroupAccess   *MemberAccess `json:"group_access"`
}

type Project struct {
	ID                int                `json:"id"`
	PathWithNamespace string             `json:"path_with_namespace"`
	Permissions       ProjectPermissions `json:"permissions"`
}

// AccessLevel is the higher of the project and group membership levels.
func (permissions ProjectPermissions) AccessLevel() int {
	level := NoAccess
	for _, access := range []*MemberAccess{permissions.ProjectAccess, permissions.GroupAccess} {
		if access != nil {
			level = max(level, access.AccessLevel)
		}
	}
	return level
}

// CurrentToken describes the token itself (GitLab 15.5+).
func (client *Client) CurrentToken(ctx context.Context) (PersonalAccessToken, error) {
	var token PersonalAccessToken
	err := client.get(ctx, "/personal_access_tokens/self", nil, &token)
	return token, err
}

func (client *Client) CurrentUser(ctx context.Context) (User, error) {
	var user User
	err := client.get(ctx, "/user", nil, &user)
	return user, err
}

func (client *Client) Project(ctx context.Context, projectPath string) (Project, error) {
	var project Project
	err := client.get(ctx, "/projects/"+ProjectID(projectPath), nil, &project)
	return project, err
}
