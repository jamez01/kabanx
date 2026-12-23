package notify

import (
	"log"

	"github.com/gen2brain/beeep"
)

// Send fires a best-effort native OS notification. Errors are logged and ignored
// so headless CI/desktop environments without notification daemons remain unaffected.
func Send(title, message string) {
	if err := beeep.Notify(title, message, ""); err != nil {
		log.Printf("notify warning (non-fatal): %v", err)
	}
}
