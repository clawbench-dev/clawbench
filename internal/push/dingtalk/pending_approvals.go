package dingtalk

import "time"

// pendingApprovalsForUser lists the live approval cards addressed to one user,
// backing "/pending". Cards resolved elsewhere are already dropped from the
// registry, so what remains is exactly what still awaits their click.
func pendingApprovalsForUser(userID string) []pendingApproval {
	return approvals.forUser(userID)
}

func (r *approvalRegistry) forUser(userID string) []pendingApproval {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cleanupLocked(time.Now())
	var out []pendingApproval
	for _, p := range r.byTrack {
		if p.UserID == userID {
			cp := *p
			out = append(out, cp)
		}
	}
	return out
}
