package handler

import (
	"crypto/sha512"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"

	"github.com/google/uuid"

	"github.com/gin-gonic/gin"
	"github.com/sasaefulanwar/medifinder/internal/service"
)

type PaymentHandler struct {
	Service *service.PaymentService
}

type MidtransNotification struct {
	OrderID           string `json:"order_id"`
	StatusCode        string `json:"status_code"`
	GrossAmount       string `json:"gross_amount"`
	SignatureKey      string `json:"signature_key"`
	TransactionStatus string `json:"transaction_status"`
	FraudStatus       string `json:"fraud_status"`
}

func verifyMidtransSignature(req MidtransNotification, serverKey string) bool {
	raw := req.OrderID + req.StatusCode + req.GrossAmount + serverKey

	hash := sha512.Sum512([]byte(raw))
	expected := hex.EncodeToString(hash[:])

	return expected == req.SignatureKey
}

func (h *PaymentHandler) SyncStatus(c *gin.Context) {
	orderID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ID pesanan tidak valid"})
		return
	}
	if err := h.Service.SyncPendingPayment(c.Request.Context(), c.GetString("user_id"), orderID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Pesanan tidak ditemukan"})
			return
		}
		fmt.Println("Payment status sync failed:", err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "Status pembayaran belum dapat diperiksa"})
		return
	}
	c.Status(http.StatusNoContent)
}

// PaymentNotification godoc
// @Summary Webhook notifikasi pembayaran
// @Description Endpoint callback dari Midtrans untuk update status transaksi (tidak untuk publik)
// @Tags Payment
// @Accept json
// @Produce json
// @Param payload body dto.PaymentNotification true "Midtrans notification payload"
// @Success 200 {object} map[string]string "ok"
// @Failure 400 {object} map[string]string "invalid payload"
// @Failure 401 {object} map[string]string "invalid signature"
// @Failure 500 {object} map[string]string "internal error"
// @Router /payment/notify [post]
func (h *PaymentHandler) Notification(c *gin.Context) {

	var req struct {
		OrderID           string `json:"order_id"`
		StatusCode        string `json:"status_code"`
		GrossAmount       string `json:"gross_amount"`
		SignatureKey      string `json:"signature_key"`
		TransactionStatus string `json:"transaction_status"`
		FraudStatus       string `json:"fraud_status"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		fmt.Println("❌ invalid JSON payload:", err)
		c.JSON(200, gin.H{"message": "ignored"})
		return
	}

	if req.OrderID == "" || req.SignatureKey == "" {
		fmt.Println("❌ missing required fields")
		c.JSON(200, gin.H{"message": "ignored"})
		return
	}

	if !verifyMidtransSignature(req, os.Getenv("MIDTRANS_SERVER_KEY")) {
		fmt.Println("❌ invalid signature:", req.OrderID)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid signature"})
		return
	}

	if err := h.Service.HandleNotification(
		req.OrderID,
		req.TransactionStatus,
		req.FraudStatus,
	); err != nil {
		fmt.Println("❌ service error:", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "payment update failed"})
		return
	}

	c.JSON(200, gin.H{"message": "ok"})
}
