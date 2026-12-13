// SPDX-License-Identifier: Apache-2.0
package claude

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/zoumo/agent-sdk-go/internal/queue"
)

// StopTask requests stop_task on this connection. Success acknowledges the
// request. Task notifications and lists independently report its lifecycle.
// admit, if set, rechecks the caller's authority under the native write gate.
func (s *Session) StopTask(ctx context.Context, taskID string, admit func() error) error {
	const subtype = "stop_task"
	if ctx == nil {
		return dispatchFailure(subtype, queue.ErrNilContext)
	}
	if strings.TrimSpace(taskID) == "" {
		return dispatchFailure(subtype, fmt.Errorf("%w: task ID is required", ErrInvalidInput))
	}
	request := map[string]string{"subtype": subtype, "task_id": taskID}
	_, err := s.client.controlWithAdmission(ctx, subtype, request, false, nil, admit)
	var rejected *ControlError
	if errors.As(err, &rejected) && (rejected.Message == "Unsupported control request subtype" ||
		rejected.Message == "Unsupported control request subtype: stop_task") {
		return fmt.Errorf("%w: %w", ErrUnsupported, rejected)
	}
	return dispatchFailure(subtype, err)
}
