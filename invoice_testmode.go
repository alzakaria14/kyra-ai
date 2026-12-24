package main

import (
	"errors"
	"html/template"
	"io"
	"strconv"
)

func rupiah(v int64) string {
	s := strconv.FormatInt(v, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "." + s[i:]
	}
	return "Rp" + s
}

func (a *App) invoiceTest(args []string, w io.Writer) error {
	if len(args) != 1 {
		return errors.New("gunakan invoice-test <id pesanan>")
	}
	id, e := strconv.ParseInt(args[0], 10, 64)
	if e != nil || id <= 0 {
		return errors.New("ID pesanan tidak valid")
	}
	type line struct {
		Name               string
		Qty, Price, Amount int64
	}
	var inv struct {
		ID, Subtotal, Shipping, Total int64
		Date                          string
		Items                         []line
	}
	inv.ID = id
	inv.Date = makassarNow().Format("02 Jan 2006")
	if e = a.db.QueryRow("SELECT subtotal,shipping_cost,total FROM orders WHERE id=?", id).Scan(&inv.Subtotal, &inv.Shipping, &inv.Total); e != nil {
		return e
	}
	rows, e := a.db.Query("SELECT product_name,quantity,unit_price FROM order_items WHERE order_id=? ORDER BY id", id)
	if e != nil {
		return e
	}
	defer rows.Close()
	var sum int64
	for rows.Next() {
		var l line
		if e = rows.Scan(&l.Name, &l.Qty, &l.Price); e != nil {
			return e
		}
		l.Amount = l.Price * l.Qty
		sum += l.Amount
		inv.Items = append(inv.Items, l)
	}
	if e = rows.Err(); e != nil {
		return e
	}
	if len(inv.Items) == 0 || sum != inv.Subtotal || sum+inv.Shipping != inv.Total {
		return errors.New("rincian pesanan tidak sesuai total")
	}
	return invoicePreview.Execute(w, inv)
}

var invoicePreview = template.Must(template.New("preview").Funcs(template.FuncMap{"rp": rupiah}).Parse(`<!doctype html>
<html lang="id"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Kyra • Invoice uji #{{.ID}}</title>
<style>
body{margin:0;background:#eff4f4;color:#153633;font:16px/1.55 system-ui}main{max-width:660px;margin:6vh auto;padding:5%;background:white;border-top:6px solid #087465}
header,section{display:flex;justify-content:space-between;align-items:center;gap:12px}header{font-weight:800;font-size:24px}small{font-size:12px;letter-spacing:1px;color:#884112;background:#fff0d6;padding:5px 10px}h1{font-size:26px;margin:48px 0 0}p{color:#506967;margin:4px 0 28px}section{padding:14px 0;border-bottom:1px solid #dae5e2}strong{white-space:nowrap}footer{margin:36px 0 8px;font-size:14px;color:#516661}b{color:#087465;font-size:22px} @media print{body{background:white}main{margin:0 auto}}
</style><main><header>Kyra <small>SIMULASI</small></header>
<h1>Invoice uji #{{.ID}}</h1><p>{{.Date}}</p>
{{range .Items}}<section><div>{{.Name}}<br>{{.Qty}} × {{rp .Price}}</div><strong>{{rp .Amount}}</strong></section>{{end}}
<section>Subtotal <strong>{{rp .Subtotal}}</strong></section>
<section>Ongkos kirim <strong>{{rp .Shipping}}</strong></section>
<section>Total <b>{{rp .Total}}</b></section>
<footer>Pratinjau lokal untuk pengujian. Tidak dapat dibayar dan tidak berlaku sebagai bukti pembayaran.</footer></main></html>`))
