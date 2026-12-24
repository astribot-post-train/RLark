package rlarkctl

import "net/http"

var accountGroups = []group{
	{name: "sshkey", short: "SSH public keys", operations: []operation{
		{verb: "list", method: http.MethodGet, path: sshKeys, short: "List SSH public keys",
			query:  optional("user"),
			answer: listOf([]column{{"USER", "user"}, {"INDEX", "index"}, {"KEY", "public_key"}, {"ADDED", "added_at"}, {"NOTES", "notes"}})},
		{verb: "add", arguments: takes("user"), method: http.MethodPost, path: sshKeys, short: "Add a public key",
			body: bodyForm{
				own:    func(args []string) object { return object{"user": args[0]} },
				fields: []parameter{{path: "public_key", required: true}, {path: "notes"}},
			},
			unasked: "it is new: the user's other keys stay"},
	}},
	{name: "secret", short: "Job secrets", operations: []operation{
		{verb: "list", method: http.MethodGet, path: "/api/v1/secrets", short: "List Job secrets; never their values",
			answer: listOf([]column{
				{"NAME", "name"}, {"DESCRIPTION", "description"}, {"CLUSTERS", "clusters"}, {"KEYS", "keys"}, {"BY", "createdBy"},
				{"CREATED", "createdAt"},
			})},
		{verb: "create", method: http.MethodPost, path: "/api/v1/secrets",
			short: "Create a Job secret (--file: name, description, clusters, data)", body: bodyForm{whole: true},
			unasked: "it is new: a name that exists is refused"},
		{verb: "update", arguments: takes("name"), method: http.MethodPut, path: "/api/v1/secrets/{name}",
			short: "Replace a Job secret's clusters, and its values if given (--file: clusters, data)",
			body:  bodyForm{whole: true, private: []string{"data"}}, note: "The clusters named are all the clusters it stays in."},
		{verb: "delete", arguments: takesEach("name"), method: http.MethodDelete, path: "/api/v1/secrets/{name}",
			short: "Delete a Job secret", note: "It goes from the management plane and its clusters."},
	}},
	{name: "serviceaccount", short: "Service accounts", operations: []operation{
		{verb: "list", method: http.MethodGet, path: "/api/v1/service-accounts",
			short: "List service accounts; never their tokens",
			answer: listOf([]column{
				{"NAME", "name"}, {"DESCRIPTION", "description"}, {"ROLE", "role"}, {"TENANTS", "tenantIds"},
				{"CLUSTERS", "deliverClusters"}, {"BY", "createdBy"}, {"CREATED", "createdAt"},
			})},
		{verb: "create", method: http.MethodPost, path: "/api/v1/service-accounts",
			short: "Create a service account; its token is given once, to --out",
			body: bodyForm{
				fields: []parameter{
					{path: "name", required: true}, {path: "description"}, {path: "role", value: "user"},
					{path: "tenant_ids", kind: listField}, {path: "deliver", kind: mapField},
				},
			},
			answer: answerForm{kind: sealedAnswer}, note: "Refused when a Job secret has the name it is to be delivered under."},
		{verb: "rotate", arguments: takes("name"), method: http.MethodPost, path: "/api/v1/service-accounts/{name}/token",
			short: "Replace a service account's token, to --out", answer: answerForm{kind: sealedAnswer},
			note: "The earlier token stops working at once."},
		{verb: "delete", arguments: takesEach("name"), method: http.MethodDelete, path: "/api/v1/service-accounts/{name}",
			short: "Delete a service account", note: "Its token stops working and its delivered secret goes."},
	}},
	{name: "user", short: "Console users, sessions and the audit log", operations: []operation{
		{verb: "me", method: http.MethodGet, path: "/api/iam/me", short: "Who the session is"},
		{verb: "list", method: http.MethodGet, path: consoleUsers, short: "List console users",
			answer: answerForm{kind: listAnswer, columns: []column{
				{"ID", "id"}, {"USERNAME", "username"}, {"DISPLAY", "displayName"}, {"ROLE", "role"}, {"DISABLED", "disabled"},
				{"LASTLOGIN", "lastLoginAt"},
			}, rows: rowsAt("users")}},
		{verb: "create", method: http.MethodPost, path: consoleUsers, short: "Create a console user",
			body: bodyForm{
				fields: []parameter{
					{path: "username", required: true}, {path: "displayName", required: true}, {path: "role", required: true},
					{path: "disabled", kind: boolField},
				},
				secrets: required("password"),
			},
			unasked: "it is new: a name that exists is refused"},
		{verb: "update", arguments: takesEach("id"), method: http.MethodPut, path: consoleUsers + "/{id}",
			short: "Change a user's display name and role",
			body: bodyForm{
				fields: []parameter{
					{path: "displayName", required: true}, {path: "role", required: true}, {path: "disabled", kind: boolField},
				},
			},
			note: "Its role is what it may do from then on; a disabled user's sessions end."},
		{verb: "delete", arguments: takesEach("id"), method: http.MethodDelete, path: consoleUsers + "/{id}", short: "Delete a user"},
		{verb: "reset-password", arguments: takesEach("id"), method: http.MethodPost, path: consoleUsers + "/{id}/reset-password",
			short: "Set a user's password", body: bodyForm{secrets: required("newPassword")}, note: "The user's sessions end."},
		{verb: "password", method: http.MethodPost, path: "/api/iam/password",
			short: "Change one's own password; sign in again after it",
			body:  bodyForm{secrets: required("currentPassword", "newPassword")}},
		{verb: "sessions", method: http.MethodGet, path: "/api/iam/sessions", short: "One's own sessions",
			answer: answerForm{kind: listAnswer, columns: []column{
				{"ID", "id"}, {"CREATED", "createdAt"}, {"SEEN", "lastSeenAt"}, {"EXPIRES", "expiresAt"}, {"IP", "ip"},
				{"CURRENT", "current"}, {"REVOKED", "revokedAt"},
			}, rows: rowsAt("sessions")}},
		{verb: "revoke-others", method: http.MethodPost, path: "/api/iam/sessions/revoke-others",
			short: "End one's other sessions", note: "Every other session of yours ends."},
		{verb: "audit", method: http.MethodGet, path: "/api/iam/audit", short: "The audit log",
			query: optional("actor", "action", "result", "limit"),
			answer: answerForm{kind: listAnswer, columns: []column{
				{"TIME", "time"}, {"ACTOR", "actor"}, {"ACTION", "action"}, {"TARGET", "target"}, {"RESULT", "result"},
				{"IP", "ip"},
			}, rows: rowsAt("events")}},
	}},
	{name: "tenant", short: "Tenants and the Gateway's users", operations: []operation{
		{verb: "list", method: http.MethodGet, path: "/api/v1/tenants", short: "List tenants", answer: listOf(nil)},
		{verb: "get", arguments: takes("id"), method: http.MethodGet, path: "/api/v1/tenants/{id}", short: "Read a tenant"},
		{verb: "me", method: http.MethodGet, path: "/api/v1/users/me", short: "Who the Gateway takes the caller for"},
		{verb: "users", method: http.MethodGet, path: "/api/v1/users", short: "The Gateway's users"},
		{verb: "user", arguments: takes("id"), method: http.MethodGet, path: "/api/v1/users/{id}", short: "Read a Gateway user"},
	}},
	{name: "systemconfig", short: "System settings", operations: []operation{
		{verb: "get", method: http.MethodGet, path: "/api/v1/system-config", short: "Read the system settings"},
		{verb: "set", method: http.MethodPut, path: "/api/v1/system-config",
			short: "Save settings: the SSH jump host by flags, the log store by --file",
			body:  bodyForm{fields: optional("ssh.jumpHost", "ssh.jumpPort"), private: []string{"log"}},
			note:  "Each section given (ssh, log) replaces the stored one whole."},
		{verb: "api-reference", method: http.MethodGet, path: "/api/v1/api-reference",
			short: "The API as the console's reference page shows it"},
	}},
}
