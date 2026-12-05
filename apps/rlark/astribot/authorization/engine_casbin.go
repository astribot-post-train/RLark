//go:build astribot_casbin

package authorization

import (
	"github.com/casbin/casbin/v3"
	"github.com/casbin/casbin/v3/model"
)

const casbinModel = `
[request_definition]
r = scope, role, method, path

[policy_definition]
p = scope, roles, methods, path, eft

[policy_effect]
e = some(where (p.eft == allow)) && !some(where (p.eft == deny))

[matchers]
m = r.scope == p.scope && rolesMatch(r.role, p.roles) && (p.methods == "*" || methodsMatch(r.method, p.methods)) && pathMatch(r.path, p.path)
`

func compilePolicy(policies [][]string) func(string, string, string, string) bool {
	model, err := model.NewModelFromString(casbinModel)
	if err != nil {
		panic("parse Astribot Casbin model: " + err.Error())
	}
	enforcer, err := casbin.NewSyncedEnforcer(model)
	if err != nil {
		panic("initialize Astribot Casbin: " + err.Error())
	}
	wrap := func(match func(string, string) bool) func(...interface{}) (interface{}, error) {
		return func(args ...interface{}) (interface{}, error) {
			return match(args[0].(string), args[1].(string)), nil
		}
	}
	enforcer.AddFunction("rolesMatch", wrap(containsWord))
	enforcer.AddFunction("methodsMatch", wrap(containsWord))
	enforcer.AddFunction("pathMatch", wrap(matchesPath))
	if added, err := enforcer.AddPolicies(policies); err != nil {
		panic("load Astribot Casbin policy: " + err.Error())
	} else if !added {
		panic("Astribot Casbin policy contains duplicate rules")
	}
	return func(scope, role, method, address string) bool {
		ok, err := enforcer.Enforce(scope, role, method, address)
		return err == nil && ok
	}
}
