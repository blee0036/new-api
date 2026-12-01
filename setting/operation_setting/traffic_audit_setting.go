package operation_setting

import (
	"strconv"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

const (
	TrafficAuditSettingName             = "traffic_audit_setting"
	TrafficAuditEnabledOptionKey        = "traffic_audit_setting.enabled"
	TrafficAuditRetentionDaysOptionKey  = "traffic_audit_setting.retention_days"
	TrafficAuditMaxFileSizeOptionKey    = "traffic_audit_setting.max_file_size_mb"
	TrafficAuditMaxTotalSizeOptionKey   = "traffic_audit_setting.max_total_size_gb"
	defaultTrafficAuditRetentionDays    = 30
	trafficAuditRetentionDaysUpperBound = 36500
	trafficAuditSizeUpperBound          = 1048576
)

// TrafficAuditSetting controls the traffic audit files: every relay request,
// with the client and upstream bodies in full, written to hourly files in the
// server log directory.
type TrafficAuditSetting struct {
	Enabled bool `json:"enabled"`
	// RetentionDays is how long compressed files are kept; 0 keeps them
	// forever.
	RetentionDays int `json:"retention_days"`
	// MaxFileSizeMB starts a new file within the hour once the current one
	// reaches this size; 0 splits files by hour only.
	MaxFileSizeMB int `json:"max_file_size_mb"`
	// MaxTotalSizeGB caps the folder: past it the oldest compressed files are
	// deleted. 0 sets no limit.
	MaxTotalSizeGB int `json:"max_total_size_gb"`
}

// TrafficAuditLimits are the rotation and cleanup settings of the traffic
// audit files, in the units the writer uses.
type TrafficAuditLimits struct {
	RetentionDays int
	MaxFileBytes  int64
	MaxTotalBytes int64
}

var trafficAuditSetting = TrafficAuditSetting{
	RetentionDays: defaultTrafficAuditRetentionDays,
}

// The relay hot path reads these instead of the struct, which option updates
// write by reflection.
var (
	trafficAuditEnabled atomic.Bool
	trafficAuditLimits  atomic.Pointer[TrafficAuditLimits]
)

func init() {
	config.GlobalConfig.Register(TrafficAuditSettingName, &trafficAuditSetting)
	SyncTrafficAuditSetting()
}

// SyncTrafficAuditSetting publishes the stored setting to the hot path. Call
// it after the setting is loaded or updated.
func SyncTrafficAuditSetting() {
	trafficAuditEnabled.Store(trafficAuditSetting.Enabled)
	trafficAuditLimits.Store(&TrafficAuditLimits{
		RetentionDays: max(trafficAuditSetting.RetentionDays, 0),
		MaxFileBytes:  int64(max(trafficAuditSetting.MaxFileSizeMB, 0)) << 20,
		MaxTotalBytes: int64(max(trafficAuditSetting.MaxTotalSizeGB, 0)) << 30,
	})
}

func TrafficAuditEnabled() bool {
	return trafficAuditEnabled.Load()
}

func GetTrafficAuditLimits() TrafficAuditLimits {
	return *trafficAuditLimits.Load()
}

func ValidateTrafficAuditOption(key, value string) error {
	switch key {
	case TrafficAuditEnabledOptionKey:
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return common.NewMessage("Invalid traffic audit switch value")
		}
		if enabled && *common.LogDir == "" {
			return common.NewMessage("Traffic audit needs a server log directory; start the server with --log-dir")
		}
	case TrafficAuditRetentionDaysOptionKey:
		days, err := strconv.Atoi(value)
		if err != nil || days < 0 || days > trafficAuditRetentionDaysUpperBound {
			return common.NewMessage("Traffic audit retention must be a whole number of days from 0 to 36500")
		}
	case TrafficAuditMaxFileSizeOptionKey:
		size, err := strconv.Atoi(value)
		if err != nil || size < 0 || size > trafficAuditSizeUpperBound {
			return common.NewMessage("Traffic audit file size must be a whole number of MB from 0 to 1048576")
		}
	case TrafficAuditMaxTotalSizeOptionKey:
		size, err := strconv.Atoi(value)
		if err != nil || size < 0 || size > trafficAuditSizeUpperBound {
			return common.NewMessage("Traffic audit total size must be a whole number of GB from 0 to 1048576")
		}
	}
	return nil
}
