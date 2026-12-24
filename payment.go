package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"

	"strconv"
	"time"
)

func (a *App) migratePayments() error {
	for name, definition := range map[string]string{"reference_no": "VARCHAR(40) UNIQUE", "nicepay_tx_id": "VARCHAR(255) UNIQUE", "payment_url": "TEXT", "expires_at": "DATETIME", "paid_at": "DATETIME"} {
		var count int
		if err := a.db.QueryRow("SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='orders' AND column_name=?", name).Scan(&count); err != nil {
			return err
		}
		if count == 0 {
			if _, err := a.db.Exec("ALTER TABLE orders ADD COLUMN " + name + " " + definition); err != nil {
				return err
			}
		}
	}
	return nil
}

func token(parts ...string) string {
	hash := sha256.New()
	for _, s := range parts {
		hash.Write([]byte(s))
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}
func makassarNow() time.Time { return time.Now().In(time.FixedZone("WITA", 8*3600)) }
func secureURL(raw string) bool {
	u, e := url.Parse(raw)
	return e == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil
}

type paymentResponse struct {
	ResultCd, TXid, PaymentURL, Status, ReferenceNo, Amt, Currency, IMid string
}

func (a *App) nicepay(ctx context.Context, path string, data map[string]string) (paymentResponse, error) {
	var out paymentResponse
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	client := *a.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	api := App{client: &client}
	if err := api.postJSON(ctx, a.cfg.NPURL+"/nicepay/"+path, data, &out, nil); err != nil {
		return out, errors.New("permintaan NICEPAY gagal")
	}
	if out.ResultCd != "0000" {
		return out, fmt.Errorf("NICEPAY %s resultCd %.8q", path, out.ResultCd)
	}
	return out, nil
}
func (a *App) createInvoiceForDraft(ctx context.Context, c Customer, d OrderSummary, ip, postal, agent string) (string, error) {
	cfg := a.cfg
	if cfg.MID == "" || cfg.MerchantKey == "" || !secureURL(cfg.NPURL) || d.Total <= 0 {
		return "", errors.New("cek konfigurasi NICEPAY, URL HTTPS dan total")
	}
	if !secureURL(cfg.Callback) || !secureURL(cfg.Notification) {
		return "", errors.New("NICEPAY memerlukan PUBLIC_BASE_URL HTTPS atau override URL callback dan notification HTTPS")
	}
	now := makassarNow()
	expiry := now.Add(24 * time.Hour)
	stamp := now.Format("20060102150405")
	ref := fmt.Sprintf("K%dT%d", d.ID, now.UnixMilli())
	amt := strconv.FormatInt(d.Total, 10)
	cart, _ := json.Marshal(map[string]any{"count": "1", "item": []map[string]any{{"goods_id": ref, "goods_name": "Pesanan Kyra", "goods_detail": "Produk dan ongkir", "goods_amt": amt, "goods_quantity": "1"}}})
	payload := map[string]string{
		"timeStamp": stamp, "iMid": cfg.MID, "payMethod": "00", "currency": "IDR", "amt": amt, "referenceNo": ref, "callBackUrl": cfg.Callback, "dbProcessUrl": cfg.Notification,
		"merchantToken": token(stamp, cfg.MID, ref, amt, cfg.MerchantKey), "cartData": string(cart), "goodsNm": "Pesanan Kyra",
		"billingNm": d.RecipientName, "billingPhone": c.Phone, "billingEmail": cfg.BillingEmail, "billingAddr": d.ShippingAddress, "billingCity": d.City, "billingState": c.Province, "billingCountry": "Indonesia",
		"deliveryNm": d.RecipientName, "deliveryPhone": c.Phone, "deliveryAddr": d.ShippingAddress, "deliveryCity": d.City, "deliveryState": c.Province, "deliveryCountry": "Indonesia",
		"description": "Pesanan Kyra " + ref, "bankCd": "", "mitraCd": "", "merFixAcctId": "",
		"paymentExpDt": expiry.Format("20060102"), "paymentExpTm": expiry.Format("150405"), "payValidDt": expiry.Format("20060102"), "payValidTm": expiry.Format("150405"),
		"userSessionID": ref, "userLanguage": "id", "userAgent": agent, "userIP": ip, "billingPostCd": postal, "deliveryPostCd": postal, "instmntType": "2", "instmntMon": "1", "recurrOpt": "0", "vacctValidDt": expiry.Format("20060102"), "vacctValidTm": expiry.Format("150405"),
	}
	// Reserve the draft before contacting the provider. Never expose an unpersisted link.
	res, err := a.db.ExecContext(ctx, "UPDATE orders SET reference_no=? WHERE id=? AND customer_id=? AND total=? AND status='draft' AND reference_no IS NULL", ref, d.ID, c.ID, d.Total)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", errors.New("draft sudah diproses")
	}
	defer func() {
		_, e := a.db.Exec("UPDATE orders SET reference_no=NULL WHERE id=? AND reference_no=? AND status='draft'", d.ID, ref)
		if e != nil {
			log.Print("gagal melepas reservasi draft")
		}
	}()
	out, err := a.nicepay(ctx, "redirect/v2/registration", payload)
	if err != nil {
		return "", err
	}
	if out.TXid == "" || !secureURL(out.PaymentURL) {
		return "", errors.New("respons registrasi tidak lengkap")
	}
	u, _ := url.Parse(out.PaymentURL)
	q := u.Query()
	q.Set("tXid", out.TXid)
	u.RawQuery = q.Encode()
	res, err = a.db.Exec("UPDATE orders SET status='awaiting_payment',nicepay_tx_id=?,payment_url=?,expires_at=? WHERE id=? AND reference_no=? AND status='draft'", out.TXid, u.String(), expiry.Format(time.DateTime), d.ID, ref)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", errors.New("gagal menyimpan checkout")
	}
	return u.String(), nil
}
func acknowledgeNicepay(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, `{"resultCd":"200","resultMsg":"SUCCESS"}`)
}

func paymentReturn(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprint(w, "Status pembayaran akan diverifikasi oleh Kyra. Silakan kembali ke WhatsApp.")
}
func (a *App) notification(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	cfg := a.cfg
	if cfg.MID == "" || cfg.MerchantKey == "" || !secureURL(cfg.NPURL) {
		w.WriteHeader(503)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 65536)
	if r.ParseForm() != nil {
		w.WriteHeader(400)
		return
	}
	get := r.PostForm.Get
	id, ref, amt := get("tXid"), get("referenceNo"), get("amt")
	if id == "" || ref == "" || amt == "" || get("iMid") != "" && get("iMid") != cfg.MID || !hmac.Equal([]byte(token(cfg.MID, id, amt, cfg.MerchantKey)), []byte(get("merchantToken"))) {
		w.WriteHeader(403)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	var oid, cid, total int64
	var state, phone string
	err := a.db.QueryRowContext(ctx, `SELECT o.id,o.customer_id,o.total,o.status,c.phone FROM orders o JOIN customers c ON c.id=o.customer_id WHERE o.reference_no=BINARY ? AND o.nicepay_tx_id=BINARY ?`, ref, id).Scan(&oid, &cid, &total, &state, &phone)
	if err != nil {
		w.WriteHeader(503)
		return
	}
	if amt != strconv.FormatInt(total, 10) {
		w.WriteHeader(400)
		return
	}
	if state == "paid" || get("status") != "0" {
		acknowledgeNicepay(w)
		return
	}
	stamp := makassarNow().Format("20060102150405")
	out, err := a.nicepay(ctx, "direct/v2/inquiry", map[string]string{"timeStamp": stamp, "iMid": cfg.MID, "tXid": id, "referenceNo": ref, "amt": amt, "merchantToken": token(stamp, cfg.MID, ref, amt, cfg.MerchantKey)})
	if err != nil || out.Status != "0" || out.Amt != amt || out.TXid != id || out.ReferenceNo != ref || out.Currency != "" && out.Currency != "IDR" || out.IMid != "" && out.IMid != cfg.MID {
		w.WriteHeader(502)
		return
	}
	// One conditional write atomically releases the order for processing.
	res, err := a.db.ExecContext(ctx, "UPDATE orders SET status='paid',paid_at=UTC_TIMESTAMP()+INTERVAL 8 HOUR WHERE id=? AND total=? AND reference_no=? AND nicepay_tx_id=? AND status IN ('awaiting_payment','expired')", oid, total, ref, id)
	if err != nil {
		w.WriteHeader(500)
		return
	}
	if n, _ := res.RowsAffected(); n == 1 {
		msg := paymentStatusMessage("paid")
		if a.sendWA(ctx, phone, msg) != nil {
			log.Printf("notifikasi pesanan %d gagal", oid)
		} else if a.saveMessage(cid, "outbound", msg) != nil {
			log.Print("gagal menyimpan riwayat pembayaran")
		}
	}
	acknowledgeNicepay(w)
}
func (a *App) expireOrders() error {
	_, err := a.db.Exec("UPDATE orders SET status='expired' WHERE status='awaiting_payment' AND expires_at<=UTC_TIMESTAMP()+INTERVAL 8 HOUR")
	return err
}
func (a *App) expiryWorker() {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		if a.expireOrders() != nil {
			log.Print("gagal memeriksa masa berlaku pembayaran")
		}
		<-tick.C
	}
}
