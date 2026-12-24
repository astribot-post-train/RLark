package rlarkctl

import "net/http"

const (
	imageRegistries = "/api/v1/image-registries"
	storageClasses  = "/api/v1/storage/storageclass"
)

var storageGroups = []group{
	{name: "registry", short: "Image registries", operations: []operation{
		{verb: "list", method: http.MethodGet, path: imageRegistries, short: "List registries",
			answer: listOf([]column{
				{"ID", "id"}, {"NAME", "name"}, {"REGISTRY", "registry"}, {"USERNAME", "username"},
				{"CLUSTERS", "clusterSelection"},
			})},
		{verb: "get", arguments: takes("id"), method: http.MethodGet, path: imageRegistries + "/{id}",
			short: "Read a registry"},
		{verb: "create", method: http.MethodPost, path: imageRegistries, short: "Add a registry",
			body: bodyForm{
				fields: []parameter{
					{path: "name", required: true}, {path: "registry", required: true}, {path: "username"},
					{path: "clusterSelection.mode", value: "None"}, {path: "clusterSelection.clusters", kind: listField},
				},
				secrets: required("password"),
			},
			note: "The clusters selected get its pull credential."},
		{verb: "update", arguments: takes("id"), method: http.MethodPut, path: imageRegistries + "/{id}",
			short: "Change a registry; its password stays without --password-file",
			body: bodyForm{
				fields: []parameter{
					{path: "name", required: true}, {path: "registry", required: true}, {path: "username"},
					{path: "clusterSelection.mode", required: true}, {path: "clusterSelection.clusters", kind: listField},
				},
				secrets: optional("password"),
			},
			note: "Clusters that are not selected lose its pull credential."},
		{verb: "delete", arguments: takesEach("id"), method: http.MethodDelete, path: imageRegistries + "/{id}",
			short: "Delete a registry", note: "The clusters lose its pull credential."},
		{verb: "password", arguments: takes("id"), method: http.MethodGet, path: imageRegistries + "/{id}/password",
			short: "Read a registry's password to --out; the read is audited", answer: answerForm{kind: sealedAnswer}},
		{verb: "repositories", arguments: takes("id"), method: http.MethodGet, path: imageRegistries + "/{id}/repositories",
			short: "List a registry's repositories", query: optional("last"), answer: listOf(nil)},
		{verb: "tags", arguments: takes("id"), method: http.MethodGet, path: imageRegistries + "/{id}/tags",
			short: "List a repository's tags", query: []parameter{{path: "repository", required: true}, {path: "last"}},
			answer: listOf(nil)},
		{verb: "tag-details", arguments: takes("id"), method: http.MethodGet, path: imageRegistries + "/{id}/tag-details",
			short: "List a repository's tags with digest, time, size and platforms",
			query: []parameter{{path: "repository", required: true}, {path: "last"}},
			answer: listOf([]column{
				{"TAG", "tag"}, {"DIGEST", "digest"}, {"CREATED", "created"}, {"SIZE", "size"}, {"PLATFORMS", "platforms"},
				{"ERROR", "error"},
			})},
		{verb: "manifest", arguments: takes("id"), method: http.MethodGet, path: imageRegistries + "/{id}/manifest",
			short: "The digest a tag is", query: required("repository", "tag")},
	}},
	{name: "image", short: "Images in use", operations: []operation{
		{verb: "list", method: http.MethodGet, path: "/api/v1/images", short: "List the images Jobs use", answer: listOf(nil)},
	}},
	{name: "storage", short: "Storage classes and their files", operations: []operation{
		{verb: "list", method: http.MethodGet, path: storageClasses, short: "List storage classes",
			query: optional("clusters"),
			answer: answerForm{kind: listAnswer, columns: []column{
				{"NAME", "name"}, {"TYPE", "type"}, {"PROVIDER", "provider"}, {"BUCKET", "bucket"}, {"PREFIX", "prefix"},
				{"CLUSTERS", "clusters"}, {"DESCRIPTION", "description"},
			}, rows: classesByName}},
		{verb: "providers", method: http.MethodGet, path: storageClasses + "/provider",
			short: "The providers there are", answer: listOf([]column{{"NAME", "name"}, {"VALUE", "value"}})},
		{verb: "create", method: http.MethodPost, path: storageClasses, short: "Create a storage class (--file)",
			body: bodyForm{
				fields: []parameter{
					{path: "name", required: true}, {path: "type", required: true}, {path: "description"},
					{path: "clusters", kind: listField},
				},
				secrets: optional("access_key_secret", "password"),
			},
			unasked: "it is new: a name that exists is refused"},
		{verb: "update", arguments: takes("name"), method: http.MethodPut, path: storageClasses + "/{name}",
			short: "Replace a storage class (--file); empty secrets keep what is stored",
			body: bodyForm{
				fields: []parameter{
					{path: "type", required: true}, {path: "description"}, {path: "clusters", kind: listField},
				},
				secrets: optional("access_key_secret", "password"),
			},
			note: "The stored class becomes what is given: it leaves clusters that are not named, and another name in the " +
				"body renames it, under which Jobs then have to mount it."},
		{verb: "delete", arguments: takesEach("name"), method: http.MethodDelete, path: storageClasses + "/{name}",
			short: "Delete a storage class", note: "Jobs can no longer mount it; its files stay."},
		{verb: "ls", arguments: takes("class"), method: http.MethodGet, path: storageClasses + "/{class}/list",
			short: "List a storage's files under --prefix", query: optional("prefix", "delimiter", "marker", "maxKeys"),
			answer: answerForm{kind: listAnswer, columns: []column{
				{"KEY", "key"}, {"SIZE", "size"}, {"MODIFIED", "last_modified"},
			}, rows: filesAndFolders}},
		{verb: "url", arguments: takes("class", "key"), method: http.MethodGet,
			path: storageClasses + "/{class}/object/{key...}", short: "A signed address of a file, to --out",
			query: []parameter{{path: "expire", value: "3600"}}, answer: answerForm{kind: sealedAnswer}},
		{verb: "rm", arguments: takesEach("class", "key"), method: http.MethodDelete,
			path: storageClasses + "/{class}/object/{key...}", short: "Delete a file",
			note: "The file is deleted; it cannot be brought back."},
	}, composites: []composite{(*options).storageUpload, (*options).storageDownload}},
}
