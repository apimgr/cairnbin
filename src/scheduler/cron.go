package scheduler

import commonSchedule "github.com/apimgr/cairnbin/src/common/schedule"

// Schedule represents a parsed cron or interval expression.
type Schedule = commonSchedule.Schedule

// ParseSchedule parses a cron or interval expression.
func ParseSchedule(expression string) (Schedule, error) {
	return commonSchedule.ParseSchedule(expression)
}
