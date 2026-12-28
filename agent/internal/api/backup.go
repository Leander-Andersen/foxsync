package api

import "context"

// The administrator's backup routes (DESIGN section 97): /api/admin/backup/... The server refuses computers whose
// account holds no administrator's address.

// BackupGet reads one of them into out; path is what follows /api/admin/backup/.
func (c *Client) BackupGet(ctx context.Context, path string, out any) error {
	_, err := c.jsonCall(ctx, "GET", "/api/admin/backup/"+path, nil, out, 200)
	return err
}

// BackupPost sends in to one of them.
func (c *Client) BackupPost(ctx context.Context, path string, in, out any) error {
	_, err := c.jsonCall(ctx, "POST", "/api/admin/backup/"+path, in, out, 200)
	return err
}

// AccountStorageGet reads where an account's stored bytes are (an administrator's computer).
func (c *Client) AccountStorageGet(ctx context.Context, account string, out any) error {
	_, err := c.jsonCall(ctx, "GET", "/api/admin/accounts/"+account+"/storage", nil, out, 200)
	return err
}

// AccountCleanup deletes what the backup settings no longer keep, for one account or one profile of it.
func (c *Client) AccountCleanup(ctx context.Context, account string, in, out any) error {
	_, err := c.jsonCall(ctx, "POST", "/api/admin/accounts/"+account+"/cleanup", in, out, 200)
	return err
}
