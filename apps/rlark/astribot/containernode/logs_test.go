package containernode

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

func TestReadLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "0.log")
	base := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	at := func(seconds int) string {
		return base.Add(time.Duration(seconds) * time.Second).Format(time.RFC3339Nano)
	}
	os.WriteFile(path, []byte(at(0)+" stdout F one\n"+at(1)+" stderr F two\n"+at(2)+" stdout P thr\n"+at(2)+" stdout F ee\n"+at(3)+" stdout F four\n"), 0o644)
	for _, test := range []struct {
		name string
		opts corev1.PodLogOptions
		want string
	}{
		{"all", corev1.PodLogOptions{}, "one\ntwo\nthree\nfour\n"},
		{"tail", corev1.PodLogOptions{TailLines: ptr.To[int64](2)}, "ee\nfour\n"},
		{"tail longer than the log", corev1.PodLogOptions{TailLines: ptr.To[int64](10)}, "one\ntwo\nthree\nfour\n"},
		{"tail zero", corev1.PodLogOptions{TailLines: ptr.To[int64](0)}, ""},
		{"since", corev1.PodLogOptions{SinceTime: &metav1.Time{Time: base.Add(2 * time.Second)}}, "three\nfour\n"},
		{"limit", corev1.PodLogOptions{LimitBytes: ptr.To[int64](6)}, "one\ntw"},
		{"timestamps", corev1.PodLogOptions{TailLines: ptr.To[int64](1), Timestamps: true}, at(3) + " four\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := readLog(path, test.opts, &out, nil); err != nil {
				t.Fatal(err)
			}
			if out.String() != test.want {
				t.Fatalf("got %q, want %q", out.String(), test.want)
			}
		})
	}

	t.Run("follow reads what comes before the end", func(t *testing.T) {
		calls := 0
		follow := func() bool {
			// The container writes its last line and exits.
			if calls++; calls == 2 {
				log, _ := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
				log.WriteString(at(4) + " stdout F five\n")
				log.Close()
				return false
			}
			return true
		}
		var out bytes.Buffer
		if err := readLog(path, corev1.PodLogOptions{Follow: true, TailLines: ptr.To[int64](1)}, &out, follow); err != nil {
			t.Fatal(err)
		}
		if out.String() != "four\nfive\n" {
			t.Fatalf("got %q", out.String())
		}
	})
}

func TestARunsLogIsRotatedUnderItsReader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "3.log")
	file, err := openLog(path)
	if err != nil {
		t.Fatal(err)
	}
	log := &runLog{path: path, file: file}
	record := func(text string) []byte {
		return []byte(time.Now().Format(time.RFC3339Nano) + " stdout F " + text + "\n")
	}
	log.write(record("one"))
	calls := 0
	follow := func() bool {
		if calls++; calls == 1 {
			log.write(record("two"))
			log.size = logLimit
			log.write(record("three"))
		}
		return calls < 3
	}
	var out bytes.Buffer
	if err := readLog(path, corev1.PodLogOptions{Follow: true}, &out, follow); err != nil {
		t.Fatal(err)
	}
	if out.String() != "one\ntwo\nthree\n" {
		t.Fatalf("followed %q", out.String())
	}
	if old, err := os.ReadFile(path + ".1"); err != nil || strings.Count(string(old), "\n") != 2 {
		t.Fatalf("rotated log %q, %v", old, err)
	}
	log.file.Close()

	for _, name := range []string{"1.log", "1.log.1", "2.log", "2.log.1"} {
		os.WriteFile(filepath.Join(filepath.Dir(path), name), nil, 0o644)
	}
	removeOldLogs(filepath.Dir(path), 3)
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*"))
	for i := range left {
		left[i] = filepath.Base(left[i])
	}
	if !slices.Equal(left, []string{"2.log", "2.log.1", "3.log", "3.log.1"}) {
		t.Fatalf("logs left: %q", left)
	}
}
