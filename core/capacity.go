package core

// DiskCapacity reports space available to the current user on the volume.
type DiskCapacity struct {
	Total     uint64 `json:"total"`
	Available uint64 `json:"available"`
}
