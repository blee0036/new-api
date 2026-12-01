package operation_setting

import (
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

const (
	ServerLogRetentionDaysOptionKey = "server_log_setting.retention_days"
	ServerLogMaxTotalSizeOptionKey  = "server_log_setting.max_total_size_gb"
)

// ServerLogSetting controls the automatic cleanup of the server log files in
// the log directory.
type ServerLogSetting struct {
	// RetentionDays deletes the log files not written to for longer; 0 keeps
	// them.
	RetentionDays int `json:"retention_days"`
	// MaxTotalSizeGB deletes the least recently written log files while the
	// log files take more; 0 sets no limit.
	MaxTotalSizeGB int `json:"max_total_size_gb"`
}

var serverLogSetting = ServerLogSetting{}

func init() {
	config.GlobalConfig.Register("server_log_setting", &serverLogSetting)
}

func GetServerLogSetting() *ServerLogSetting {
	return &serverLogSetting
}

func ValidateServerLogOption(key, value string) error {
	switch key {
	case ServerLogRetentionDaysOptionKey:
		days, err := strconv.Atoi(value)
		if err != nil || days < 0 || days > 36500 {
			return common.NewMessage("Server log retention must be a whole number of days from 0 to 36500")
		}
	case ServerLogMaxTotalSizeOptionKey:
		size, err := strconv.Atoi(value)
		if err != nil || size < 0 || size > 1048576 {
			return common.NewMessage("Server log total size must be a whole number of GB from 0 to 1048576")
		}
	}
	return nil
}
