package ai

import "fmt"

// SchedulePermission bounds the tools that an unattended turn can use.
// Empty is reserved for schedules written before execution permissions existed.
type SchedulePermission string

const (
	ScheduleReadOnly        SchedulePermission = "read_only"
	ScheduleRequireApproval SchedulePermission = "require_approval"
	ScheduleAutomatic       SchedulePermission = "automatic"
)

func (t ScheduledTask) EffectivePermission() SchedulePermission {
	if t.Permission != "" {
		return t.Permission
	}
	if t.Mode == ModeAsk || t.Mode == ModePlan {
		return ScheduleReadOnly
	}
	switch t.Approval {
	case ApprovalAuto, ApprovalBypass:
		return ScheduleAutomatic
	case ApprovalReadOnly:
		return ScheduleReadOnly
	default:
		return ScheduleRequireApproval
	}
}

func (t *ScheduledTask) SetPermission(permission SchedulePermission) {
	t.Permission = permission
	switch permission {
	case ScheduleReadOnly:
		t.Approval = ApprovalReadOnly
	case ScheduleRequireApproval:
		t.Approval = ApprovalReview
	case ScheduleAutomatic:
		t.Approval = ApprovalAuto
	}
}

// Both the storage boundary and dispatcher validate the policy. Unsupported
// values must not silently become the native agent's default approval mode.
func (t *ScheduledTask) applySchedulePermission() error {
	switch t.Permission {
	case "":
		return nil
	case ScheduleAutomatic, ScheduleRequireApproval:
		if t.Mode == ModeAsk || t.Mode == ModePlan {
			return fmt.Errorf("mode %s requires read-only task permissions", t.Mode)
		}
	case ScheduleReadOnly:
	default:
		return fmt.Errorf("unknown scheduled task permission %q", t.Permission)
	}
	t.SetPermission(t.Permission)
	return nil
}

func (req TurnRequest) mcpToolRoot() string {
	if req.mcpAttachRoot != "" {
		return req.mcpAttachRoot
	}
	return req.PrimaryRoot
}
