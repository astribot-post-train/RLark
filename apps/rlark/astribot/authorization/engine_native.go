//go:build !astribot_casbin

package authorization

// Standard upstream builds consume the same embedded policy without adding a
// dependency to the RLark module. Astribot release builds select Casbin.
func compilePolicy(policies [][]string) func(string, string, string, string) bool {
	return func(scope, role, method, address string) bool {
		allowed := false
		for _, policy := range policies {
			if scope != policy[0] || !containsWord(role, policy[1]) ||
				(policy[2] != "*" && !containsWord(method, policy[2])) ||
				!matchesPath(address, policy[3]) {
				continue
			}
			if policy[4] == "deny" {
				return false
			}
			allowed = true
		}
		return allowed
	}
}
