package core

import (
	"context"
	"errors"
	"fmt"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

const StorageNoticeLabel = "Cross Ping 存储提醒"

// FormatStorageBytes reports logical attachment bytes using binary units.
func FormatStorageBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	units := [...]string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	size, i := float64(n)/1024, 0
	for size >= 1024 && i < len(units)-1 {
		size /= 1024
		i++
	}
	return fmt.Sprintf("%.1f %s", size, units[i])
}

// StorageNoticeText is the one-line body shared by wake and inbox delivery.
func StorageNoticeText(usedBytes int64, fileCount int) string {
	return fmt.Sprintf("本机私有附件占用 %s（%d 个文件），可用 crossping status 查看。", FormatStorageBytes(usedBytes), fileCount)
}

// IsStorageNotice recognizes only structured data authored by the local system.
// Sender-supplied message text and summaries never determine their notice type.
func IsStorageNotice(m Message) bool {
	return m.StorageNotice != nil && m.StorageNotice.UsedBytes >= 0 && m.StorageNotice.FileCount >= 0 &&
		m.From == (Party{System: true}) && !m.To.Remote && !m.To.System && store.ValidSessionID(m.To.Session)
}

// SendStorageNotice delivers locally using the same inbox, receipt and wake
// policy as other system messages. A wake failure still leaves a durable notice.
func SendStorageNotice(ctx context.Context, target store.Session, usedBytes int64, fileCount int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if usedBytes < 0 || fileCount < 0 {
		return errors.New("invalid attachment usage")
	}
	recipient, ok := store.Read(target.Session)
	if !ok || !store.Live(recipient) {
		return errors.New("the storage notice recipient is offline")
	}
	text := StorageNoticeText(usedBytes, fileCount)
	r, err := send(ctx, SendRequest{From: Party{System: true}, To: LocalParty(recipient),
		Body: text, Summary: text}, &store.StorageNotice{UsedBytes: usedBytes, FileCount: fileCount})
	if err != nil {
		return err
	}
	if r.Status == store.Undeliverable {
		return fmt.Errorf("storage notice %s: %s", r.ID, r.Reason)
	}
	return nil
}
