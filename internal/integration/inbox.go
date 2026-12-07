package integration

import (
	"context"
)

// Inbox returns recent messages addressed to a session or broadcast to the
// group, excluding the session's own messages, oldest first.
func (s *Store) Inbox(ctx context.Context, groupID, sessionID string, limit int) ([]Message, error) {
	g, err := s.Group(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,group_id,sender,recipient,kind,content,created_at
FROM integration_messages
WHERE group_id=? AND sender != ? AND (recipient=? OR recipient='')
ORDER BY created_at DESC LIMIT ?`, g.ID, sessionID, sessionID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		var created string
		if err := rows.Scan(&m.ID, &m.GroupID, &m.From, &m.To, &m.Kind, &m.Content, &created); err != nil {
			return nil, err
		}
		m.CreatedAt = parseTS(created)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Newest-first query; return chronological order.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}
