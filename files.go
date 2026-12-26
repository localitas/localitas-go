package client

import (
	"context"
	"net/url"
)

// ----- Files -----------------------------------------------------------------

// FileNode is a file or folder of a person's managed storage, by its ID.
// Path is only for showing where it is.
type FileNode struct {
	ID       string `json:"id"`
	OwnerID  string `json:"owner_id"`
	ParentID string `json:"parent_id,omitempty"`
	Name     string `json:"name"`
	Path     string `json:"path"`
	Kind     string `json:"kind"`
	Size     int64  `json:"size"`
	MimeType string `json:"mime_type,omitempty"`
	Hash     string `json:"hash,omitempty"`
	// LinkTargetID and TargetKind are a link's item and its kind ("dir" for
	// a folder added to one's files).
	LinkTargetID string `json:"link_target_id,omitempty"`
	TargetKind   string `json:"target_kind,omitempty"`
	ModifiedAt   int64  `json:"modified_at"`
	CreatedAt    int64  `json:"created_at"`
}

// CopyTo is where CopyNode puts the copy: the folder (its node ID, or "" or
// "root" for the root), the copy's name, and whether it takes over a file
// or folder of that name there.
type CopyTo struct {
	ParentID string `json:"parent_id"`
	Name     string `json:"name"`
	Replace  bool   `json:"replace"`
}

// CopyNode copies node id, a folder with what is in it, into to: the new
// node, or with Replace the node whose content it replaced. The copy's
// bytes count toward the quota (a 507 when they do not fit); a folder is
// never copied into itself (400), and a taken name without Replace is a
// 409.
func (c *Client) CopyNode(ctx context.Context, id string, to CopyTo) (*FileNode, error) {
	var out FileNode
	if err := c.do(ctx, "POST", "/apps/filesystem/api/nodes/"+url.PathEscape(id)+"/copy", to, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// StorageUse is a person's managed storage against their quota: QuotaBytes
// 0 is unlimited, and QuotaSet false means the default,
// core.apps.filesystem.quota.default_bytes.
type StorageUse struct {
	UsedBytes  int64 `json:"used_bytes"`
	QuotaBytes int64 `json:"quota_bytes"`
	QuotaSet   bool  `json:"quota_set"`
}

// Quota is the caller's own storage use and quota.
func (c *Client) Quota(ctx context.Context) (*StorageUse, error) {
	return c.storageUse(ctx, "GET", "/apps/filesystem/api/quota", nil)
}

// UserQuota is user userID's storage use and quota (admin).
func (c *Client) UserQuota(ctx context.Context, userID string) (*StorageUse, error) {
	return c.storageUse(ctx, "GET", "/apps/filesystem/api/users/"+url.PathEscape(userID)+"/quota", nil)
}

type setQuotaBody struct {
	QuotaBytes *int64 `json:"quota_bytes"`
}

// SetUserQuota sets user userID's quota to quotaBytes (0 unlimited, nil the
// default) and returns their use under it (admin).
func (c *Client) SetUserQuota(ctx context.Context, userID string, quotaBytes *int64) (*StorageUse, error) {
	return c.storageUse(ctx, "PUT", "/apps/filesystem/api/users/"+url.PathEscape(userID)+"/quota", setQuotaBody{QuotaBytes: quotaBytes})
}

func (c *Client) storageUse(ctx context.Context, method, path string, body any) (*StorageUse, error) {
	var out StorageUse
	if err := c.do(ctx, method, path, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ShareRequest is ShareItems's share: items shared with a user or a group
// (one of them) at a level ("read", "write" or "admin"); Notify (nil:
// true) tells the people a share is newly made with.
type ShareRequest struct {
	ItemIDs []string `json:"item_ids"`
	UserID  string   `json:"user_id,omitempty"`
	GroupID string   `json:"group_id,omitempty"`
	Level   string   `json:"level"`
	Notify  *bool    `json:"notify,omitempty"`
}

type shareResponse struct {
	Shared int `json:"shared"`
}

// ShareItems shares every item of req with its grantee, all or nothing:
// one the caller may not manage refuses them all (403, naming it), as do
// the grantee's own item or one in the trash (400). It returns how many
// were shared.
func (c *Client) ShareItems(ctx context.Context, req ShareRequest) (int, error) {
	var out shareResponse
	if err := c.do(ctx, "POST", "/apps/filesystem/api/shares", req, &out); err != nil {
		return 0, err
	}
	return out.Shared, nil
}

type groupMembers struct {
	UserIDs []string `json:"user_ids"`
}

// GroupMemberIDs returns the ID of every user in group groupID, those of
// the groups it holds too, however deep.
func (c *Client) GroupMemberIDs(ctx context.Context, groupID string) ([]string, error) {
	var out groupMembers
	if err := c.do(ctx, "GET", "/api/groups/"+url.PathEscape(groupID)+"/members", nil, &out); err != nil {
		return nil, err
	}
	return out.UserIDs, nil
}

type linkRequest struct {
	Kind     string `json:"kind"`
	ParentID string `json:"parent_id"`
	Name     string `json:"name"`
	TargetID string `json:"target_id"`
	Conflict string `json:"conflict"`
}

// AddToMyFiles adds item itemID, a file or folder shared with the caller,
// to their own files: a link in folder parentID ("root" for the root),
// named name (the item's own name when ""), named apart where the name is
// taken. The link grants nothing: it leads only as far as the share does,
// and is not listed once the share ends. It returns the link, whose
// TargetKind is the item's kind.
func (c *Client) AddToMyFiles(ctx context.Context, itemID, parentID, name string) (*FileNode, error) {
	if name == "" {
		var item FileNode
		if err := c.do(ctx, "GET", "/apps/filesystem/api/nodes/"+url.PathEscape(itemID), nil, &item); err != nil {
			return nil, err
		}
		name = item.Name
	}
	var out FileNode
	if err := c.do(ctx, "POST", "/apps/filesystem/api/nodes", linkRequest{Kind: "link", ParentID: parentID, Name: name, TargetID: itemID, Conflict: "rename"}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
