package robotssh

import (
	"context"
	"slices"
	"sort"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/jobsecret"
)

const (
	// SecretName is the job secret with people's keys, and SecretKey the authorized_keys file in it.
	SecretName = "robot-ssh-keys"
	SecretKey  = "authorized_keys"
	// What the administrator reads of it on the secrets page.
	description = "运维人员的 SSH 公钥（SSH 公钥页），s1u-robot 放到每台机器人的 x86 和 Orin 上，node-ssh-keys 放到别的节点上；由网关维护，不要手改"
	keyComment  = "rlark-operator:" // the robots know the lines they placed by it
)

// Deliver makes the job secret hold people's keys, by whose they are, for the clusters; it writes only what changed.
func Deliver(ctx context.Context, secrets jobsecret.Store, people map[string][]string, clusters []string) error {
	want := jobsecret.Secret{
		Name: SecretName, Description: description, Clusters: slices.Sorted(slices.Values(clusters)),
		Data: map[string]string{SecretKey: authorizedKeys(people)},
	}
	_, stored, err := secrets.Get(ctx, SecretName)
	if err == nil && stored.Data[SecretKey] == want.Data[SecretKey] && slices.Equal(stored.Clusters, want.Clusters) {
		return nil
	}
	return secrets.Put(ctx, "rlark:ssh-keys", want)
}

// authorizedKeys is people's keys as an authorized_keys file, each line's comment naming whose it is.
func authorizedKeys(people map[string][]string) string {
	var lines []string
	for user, keys := range people {
		for _, key := range keys {
			if fields := strings.Fields(key); len(fields) >= 2 {
				lines = append(lines, fields[0]+" "+fields[1]+" "+keyComment+user)
			}
		}
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}
