package realtime

import (
	"github.com/google/uuid"

	"github.com/kyleaupton/arrflix/internal/authz"
)

// Work-queue event names. Snake_case on the wire. Both are kicks: an operator's
// counts and lists refetch on them, so no item rides along.
const (
	NameRequestQueueUpdated   = "request_queue_updated"
	NameUnmatchedFilesUpdated = "unmatched_files_updated"
)

// RequestQueueUpdatedPayload names the request that entered or left the queue.
type RequestQueueUpdatedPayload struct {
	RequestID uuid.UUID `json:"requestId"`
}

// RequestQueueUpdated signals that a request started or stopped waiting for a
// decision. It targets requests.view.any, the grant that reads the queue.
func RequestQueueUpdated(requestID uuid.UUID) Event {
	return Event{
		Name:      NameRequestQueueUpdated,
		Recipient: Capability(authz.RequestViewAny),
		Data:      mustMarshal(RequestQueueUpdatedPayload{RequestID: requestID}),
	}
}

// UnmatchedFilesUpdatedPayload names the file whose match a person changed.
type UnmatchedFilesUpdatedPayload struct {
	FileID uuid.UUID `json:"fileId"`
}

// UnmatchedFilesUpdated signals that a person matched, unmatched or detached a
// file. Files a scan adds are announced by the scan events instead. It targets
// hygiene.read, the grant that reads the unmatched list.
func UnmatchedFilesUpdated(fileID uuid.UUID) Event {
	return Event{
		Name:      NameUnmatchedFilesUpdated,
		Recipient: Capability(authz.HygieneRead),
		Data:      mustMarshal(UnmatchedFilesUpdatedPayload{FileID: fileID}),
	}
}
