package maintenance

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/apimgr/cairnbin/src/config"
	"github.com/apimgr/cairnbin/src/database"
)

var schedulerTaskIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// SetSchedulerTaskEnabled writes the setting to its current configuration source.
func SetSchedulerTaskEnabled(configDir, taskID string, enabled bool) error {
	if !schedulerTaskIDPattern.MatchString(taskID) {
		return fmt.Errorf("invalid scheduler task id %q", taskID)
	}
	path := filepath.Join(configDir, "server.yml")
	cfg, err := config.LoadFileReadOnly(path)
	if err != nil {
		return fmt.Errorf("loading server configuration: %w", err)
	}
	source := cfg.SourceFile("scheduler." + taskID + ".enabled")
	if source == "" || source == "generated" {
		source = path
	}
	if source != path {
		info, statErr := os.Lstat(source)
		if statErr != nil {
			return fmt.Errorf("checking scheduler configuration source: %w", statErr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("scheduler configuration source %s is a read-only symlink", source)
		}
	}
	if err := config.SetConfigValue(source, "scheduler."+taskID+".enabled", enabled); err != nil {
		return fmt.Errorf("saving scheduler setting: %w", err)
	}
	return nil
}

// PrintSchedulerTasks writes the scheduler overview in stable task-id order.
func PrintSchedulerTasks(w io.Writer, tasks []database.TaskState) error {
	tasks = append([]database.TaskState(nil), tasks...)
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].TaskID < tasks[j].TaskID })
	if _, err := fmt.Fprintf(w, "%-24s %-8s %-18s %-20s %-20s %-12s %8s %8s\n", "TASK", "ENABLED", "SCHEDULE", "LAST RUN", "NEXT RUN", "STATUS", "RUNS", "FAILED"); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "%-24s %-8s %-18s %-20s %-20s %-12s %8s %8s\n", strings.Repeat("-", 24), strings.Repeat("-", 8), strings.Repeat("-", 18), strings.Repeat("-", 20), strings.Repeat("-", 20), strings.Repeat("-", 12), strings.Repeat("-", 8), strings.Repeat("-", 8)); err != nil {
		return err
	}
	for _, task := range tasks {
		enabled := "no"
		if task.Enabled {
			enabled = "yes"
		}
		if _, err := fmt.Fprintf(w, "%-24s %-8s %-18s %-20s %-20s %-12s %8d %8d\n",
			task.TaskID, enabled, task.Schedule, schedulerTime(task.LastRun), schedulerTime(task.NextRun), task.LastStatus, task.RunCount, task.FailCount); err != nil {
			return err
		}
	}
	return nil
}

// PrintSchedulerTask writes one task's status and latest persisted error.
func PrintSchedulerTask(w io.Writer, task database.TaskState) error {
	if _, err := fmt.Fprintf(w, "Task: %s\nEnabled: %t\nSchedule: %s\nStatus: %s\nLast run: %s\nNext run: %s\nRuns: %d\nFailed: %d\n",
		task.TaskID, task.Enabled, task.Schedule, task.LastStatus, schedulerTime(task.LastRun), schedulerTime(task.NextRun), task.RunCount, task.FailCount); err != nil {
		return err
	}
	if task.LastError != "" {
		_, err := fmt.Fprintf(w, "Last error: %s\n", task.LastError)
		return err
	}
	return nil
}

// PrintSchedulerHistory writes task history newest first.
func PrintSchedulerHistory(w io.Writer, history []*database.TaskHistory) error {
	if _, err := fmt.Fprintf(w, "%-20s %-12s %-12s %s\n", "STARTED", "DURATION", "STATUS", "ERROR"); err != nil {
		return err
	}
	for _, run := range history {
		if _, err := fmt.Fprintf(w, "%-20s %-12s %-12s %s\n", schedulerTime(run.StartedAt), (time.Duration(run.DurationMS) * time.Millisecond).String(), run.Status, run.ErrorMsg); err != nil {
			return err
		}
	}
	return nil
}

func schedulerTime(value time.Time) string {
	if value.IsZero() {
		return "-"
	}
	return value.Local().Format("2006-01-02 15:04:05 MST")
}
