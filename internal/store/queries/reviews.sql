-- name: CreateSessionReviewComment :exec
INSERT INTO session_review_comments (id, session_id, user_id, user_name, file_path, start_line, end_line, side, body, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetSessionReviewComment :one
SELECT * FROM session_review_comments WHERE id = ? AND session_id = ?;

-- name: ListSessionReviewComments :many
SELECT * FROM session_review_comments WHERE session_id = ? ORDER BY created_at ASC, id ASC;

-- name: ResolveSessionReviewComment :execrows
UPDATE session_review_comments SET resolved_at = ? WHERE id = ? AND session_id = ? AND resolved_at IS NULL;

-- name: DeleteSessionReviewComment :execrows
DELETE FROM session_review_comments WHERE id = ? AND session_id = ?;
