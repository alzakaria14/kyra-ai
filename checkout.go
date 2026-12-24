package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"time"
)

func (a *App) checkoutMAC(id, total, expires int64) string {
	m := hmac.New(sha256.New, []byte(a.cfg.MerchantKey))
	fmt.Fprintf(m, "kyra-checkout-v1/%s/%d/%d/%d", a.cfg.MID, id, total, expires)
	return fmt.Sprintf("%x", m.Sum(nil))
}

func (a *App) checkoutLink(d OrderSummary) (string, error) {
	if !secureURL(a.cfg.Public) || a.cfg.MerchantKey == "" || a.cfg.MID == "" || d.Total <= 0 {
		return "", errors.New("konfigurasi checkout tidak lengkap")
	}
	exp := time.Now().Add(24 * time.Hour).Unix()
	return fmt.Sprintf("%s/payment/checkout?id=%d&total=%d&exp=%d&sig=%s", a.cfg.Public, d.ID, d.Total, exp, a.checkoutMAC(d.ID, d.Total, exp)), nil
}

var postcodePattern = regexp.MustCompile("^[0-9]{5}$")
var checkoutForm = template.Must(template.New("checkout").Parse(`<!doctype html>
<html lang="id"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Pembayaran Kyra</title><style>
body{background:#eff6f5;font:16px/1.5 system-ui;color:#143a37;margin:0;padding:20px}
main{max-width:420px;margin:8vh auto;background:white;border-radius:18px;padding:30px}
strong{color:#087465}h1{margin:6px 0 24px}input,button{display:block;width:100%;padding:14px;font:inherit;box-sizing:border-box;border-radius:8px;border:1px solid #a2b8b8;margin:8px 0 22px}button{background:#087465;color:white;border:0;cursor:pointer}small{color:#526e69}
</style><main><strong>Kyra · Pesanan #{{.ID}}</strong><p>Total termasuk ongkir</p><h1>{{.Total}}</h1>
<form method="post"><label>Kode pos penerima<input name="postal" autocomplete="postal-code" inputmode="numeric" pattern="[0-9]{5}" maxlength="5" required></label>
<button>Lanjut ke NICEPAY</button></form><small>Pilih metode pembayaran di halaman NICEPAY. Jangan bagikan tautan ini.</small></main></html>`))

func (a *App) checkout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("X-Robots-Tag", "noindex")
	if r.Method != "GET" && r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	q := r.URL.Query()
	number := func(k string) int64 { v, _ := strconv.ParseInt(q.Get(k), 10, 64); return v }
	id, total, exp := number("id"), number("total"), number("exp")
	if a.cfg.MerchantKey == "" || id <= 0 || total <= 0 || exp <= time.Now().Unix() || !hmac.Equal([]byte(q.Get("sig")), []byte(a.checkoutMAC(id, total, exp))) {
		http.Error(w, "Tautan tidak valid atau sudah kedaluwarsa. Silakan konfirmasi ulang di WhatsApp.", 403)
		return
	}
	var c Customer
	d := OrderSummary{ID: id, Total: total}
	var status, link string
	err := a.db.QueryRowContext(r.Context(), `SELECT o.status,COALESCE(o.payment_url,''),o.customer_id,c.phone,COALESCE(o.recipient_name,''),COALESCE(o.shipping_address,''),COALESCE(s.city_name,''),COALESCE(s.province_name,c.destination_province,'')
 FROM orders o JOIN customers c ON c.id=o.customer_id LEFT JOIN shipping_cities s ON o.destination_city_id=s.shipping_city_id WHERE o.id=? AND o.total=?`, id, total).Scan(&status, &link, &c.ID, &c.Phone, &d.RecipientName, &d.ShippingAddress, &d.City, &c.Province)
	if err != nil {
		http.Error(w, "Pesanan tidak tersedia.", 404)
		return
	}
	if status == "paid" {
		fmt.Fprint(w, "Pesanan sudah dibayar.")
		return
	}
	if status == "awaiting_payment" && secureURL(link) {
		http.Redirect(w, r, link, 303)
		return
	}
	if status != "draft" {
		http.Error(w, "Pesanan tidak aktif.", 409)
		return
	}
	// WhatsApp link previews must never register a transaction.
	if r.Method == "GET" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		checkoutForm.Execute(w, struct {
			ID    int64
			Total string
		}{id, rupiah(total)})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	if r.ParseForm() != nil || !postcodePattern.MatchString(r.PostForm.Get("postal")) {
		http.Error(w, "Masukkan lima digit kode pos penerima.", 400)
		return
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	// Cloudflare Tunnel connects to the local server via loopback.
	if ip.IsLoopback() {
		ip = net.ParseIP(r.Header.Get("CF-Connecting-IP"))
	}
	if ip == nil || ip.IsLoopback() || ip.IsUnspecified() {
		http.Error(w, "IP pelanggan tidak tersedia. Buka tautan publik dari WhatsApp.", 400)
		return
	}
	agent := r.UserAgent()
	if len(agent) > 100 {
		agent = agent[:100]
	}
	link, err = a.createInvoiceForDraft(r.Context(), c, d, ip.String(), r.PostForm.Get("postal"), agent)
	if err != nil {
		log.Printf("checkout pesanan %d gagal: %v", id, err)
		http.Error(w, "Pembayaran belum bisa dibuat. Silakan kembali dan coba lagi.", 502)
		return
	}
	http.Redirect(w, r, link, http.StatusSeeOther)
}
