package client

import (
	"strings"
	"testing"
)

func TestCronSpecCheck_TakesNamedJobs(t *testing.T) {
	spec := CronSpec{Jobs: []CronJob{
		{ID: "cron:app:sync", Name: "sync-accounts", Tags: []string{"sync", "finance"}},
		{ID: "cron:app:cleanup", Name: "cleanup.daily_v2"},
	}}
	if err := spec.Check(); err != nil {
		t.Fatal(err)
	}
}

func TestCronSpecCheck_RefusesWhatCoreRefuses(t *testing.T) {
	for _, c := range []struct {
		name string
		jobs []CronJob
		want string
	}{
		{"no name", []CronJob{{ID: "a"}}, `job "a" has no name`},
		{"uppercase name", []CronJob{{ID: "a", Name: "Sync"}}, `name "Sync" is not lowercase letters`},
		{"name starting with a dash", []CronJob{{ID: "a", Name: "-sync"}}, `name "-sync" is not lowercase letters`},
		{"two jobs of one name", []CronJob{{ID: "a", Name: "sync"}, {ID: "b", Name: "sync"}}, `name "sync" is also the name of job "a"`},
		{"a bad tag", []CronJob{{ID: "a", Name: "sync", Tags: []string{"Fin ance"}}}, `tags: "Fin ance" is not lowercase letters`},
		{"a tag twice", []CronJob{{ID: "a", Name: "sync", Tags: []string{"x", "x"}}}, `tags: "x" is listed twice`},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := CronSpec{Jobs: c.jobs}.Check()
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Check = %v, want an error saying %s", err, c.want)
			}
		})
	}
}
