package iam

import "github.com/rlinf/rlark/apps/rlark/astribot/authorization"

func allowed(role Role, method, rawPath string) bool {
	return validRole(role) && authorization.AllowsAPI(string(role), method, rawPath)
}
