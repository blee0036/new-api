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
	defaultTrafficAuditRetentionDays    = 30
	trafficAuditRetentionDaysUpperBound = 36500
)

// TrafficAuditSetting controls the traffic audit files: every relay request,
// with the client and upstream bodies in full, written to hourly files in the
// server log directory.
type TrafficAuditSetting struct {
	Enabled bool `json:"enabled"`
	// RetentionDays is how long compressed hourly files are kept; 0 keeps
	// them forever.
	RetentionDays int `json:"retention_days"`
}

var trafficAuditSetting = TrafficAuditSetting{
	RetentionDays: defaultTrafficAuditRetentionDays,
}

// The relay hot path reads these instead of the struct, which option updates
// write by reflection.
var (
	trafficAuditEnabled       atomic.Bool
	trafficAuditRetentionDays atomic.Int64
)

func init() {
	config.GlobalConfig.Register(TrafficAuditSettingName, &trafficAuditSetting)
	SyncTrafficAuditSetting()
}

// SyncTrafficAuditSetting publishes the stored setting to the hot path. Call
// it after the setting is loaded or updated.
func SyncTrafficAuditSetting() {
	trafficAuditEnabled.Store(trafficAuditSetting.Enabled)
	trafficAuditRetentionDays.Store(int64(max(trafficAuditSetting.RetentionDays, 0)))
}

func TrafficAuditEnabled() bool {
	return trafficAuditEnabled.Load()
}

func TrafficAuditRetentionDays() int {
	return int(trafficAuditRetentionDays.Load())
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
	}
	return nil
}
