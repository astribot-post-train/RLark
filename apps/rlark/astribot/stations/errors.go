package stations

// ErrorKind describes the failure without coupling station routes to Gateway error codes.
type ErrorKind int

const (
	InvalidQuery ErrorKind = iota
	Conflict
	NotFound
	UpstreamUnavailable
	InvalidRequest
	InvalidBody
	Forbidden
	RobotBusy
)
