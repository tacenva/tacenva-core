package contract

type ChangeMetadata struct {
	Count    int64  `json:"count,omitempty"`
	ChangeID string `json:"change_id,omitempty"`
}
