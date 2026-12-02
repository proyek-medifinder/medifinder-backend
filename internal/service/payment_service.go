package service

import (
	"context"
	"errors"
	"os"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/midtrans/midtrans-go"
	"github.com/midtrans/midtrans-go/coreapi"
)

type PaymentService struct {
	DB *sqlx.DB
}

func (s *PaymentService) SyncPendingPayment(ctx context.Context, userID string, orderID uuid.UUID) error {
	var status string
	if err := s.DB.GetContext(ctx, &status, `
		SELECT status FROM transaksi WHERE id = $1 AND user_id = $2
	`, orderID, userID); err != nil {
		return err
	}
	if status != "pending" {
		return nil
	}

	serverKey := os.Getenv("MIDTRANS_SERVER_KEY")
	if serverKey == "" {
		return errors.New("missing Midtrans server key")
	}
	var client coreapi.Client
	client.New(serverKey, midtrans.Sandbox)
	result, err := client.CheckTransaction(orderID.String())
	if err != nil {
		if err.GetStatusCode() == 404 {
			return nil
		}
		return err
	}
	if result == nil || result.OrderID != orderID.String() {
		return errors.New("unexpected Midtrans order ID")
	}

	if result.TransactionStatus == "settlement" ||
		(result.TransactionStatus == "capture" && result.FraudStatus == "accept") {
		return s.HandleNotification(orderID.String(), result.TransactionStatus, result.FraudStatus)
	}
	return nil
}

func (s *PaymentService) HandleNotification(
	orderID string,
	transactionStatus string,
	fraudStatus string,
) error {

	tx, err := s.DB.Beginx()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var currentStatus string
	err = tx.Get(&currentStatus, `
		SELECT status
		FROM transaksi
		WHERE id = $1
		FOR UPDATE
	`, orderID)
	if err != nil {
		return err
	}

	// 🔒 Idempotency kuat
	if currentStatus != "pending" {
		return tx.Commit()
	}

	switch transactionStatus {

	case "capture":
		if fraudStatus != "accept" {
			return tx.Commit()
		}
		fallthrough

	case "settlement":
		if err := s.markAsPaid(tx, orderID); err != nil {
			return err
		}

	case "cancel", "deny", "expire", "failure":
		_, err = tx.Exec(`
			UPDATE transaksi
			SET status = 'cancelled'
			WHERE id = $1 AND status = 'pending'
		`, orderID)
		if err != nil {
			return err
		}

	case "refund", "partial_refund":
		_, err = tx.Exec(`
			UPDATE transaksi
			SET status = 'refunded'
			WHERE id = $1
		`, orderID)
		if err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (s *PaymentService) markAsPaid(tx *sqlx.Tx, orderID string) error {

	_, err := tx.Exec(`
		UPDATE obat o
		SET 
			stok = o.stok - d.jumlah,
			reserved_stock = o.reserved_stock - d.jumlah
		FROM detail_transaksi d
		WHERE d.obat_id = o.id
		AND d.transaksi_id = $1
	`, orderID)
	if err != nil {
		return err
	}

	// update status
	_, err = tx.Exec(`
		UPDATE transaksi
		SET status = 'paid'
		WHERE id = $1 AND status = 'pending'
	`, orderID)

	return err
}
