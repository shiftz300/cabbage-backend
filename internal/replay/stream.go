package replay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
)

// Keep stdout machine-readable and independent of the number of WS clients.
func WriteStream(ctx context.Context, w io.Writer, messages <-chan Message) error {
	enc := json.NewEncoder(w)
	for {
		select {
		case <-ctx.Done():
			return nil
		case m, ok := <-messages:
			if !ok {
				return errors.New("output fell behind, check event history")
			}
			if err := enc.Encode(m); err != nil {
				return err
			}
		}
	}
}
