package example

import "time"

type CreateRequest struct {
	Username string `json:"username" binding:"required,min=1,max=100"`
}

type UpdateRequest struct {
	Username string `json:"username" binding:"required,min=1,max=100"`
}

type Response struct {
	ID        string    `json:"id"`
	Username  string    `json:"username"`
	AvaKey    string    `json:"ava_key,omitempty"`
	Peers     int64     `json:"peers"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func toResponse(e Example) Response {
	return Response{
		ID:        e.ID,
		Username:  e.Username,
		AvaKey:    e.AvaKey,
		CreatedAt: e.CreatedAt,
		UpdatedAt: e.UpdatedAt,
	}
}

func toResponses(es []Example) []Response {
	out := make([]Response, 0, len(es))
	for _, e := range es {
		out = append(out, toResponse(e))
	}

	return out
}

func withPeers(r Response, total int64) Response {
	r.Peers = total

	return r
}
