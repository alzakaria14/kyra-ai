package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/go-sql-driver/mysql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func TestGateway(t *testing.T) {
	a := App{cfg: Config{WAFrom: "6281", WASecret: "key", WAKey: "key"}, messageQueue: make(chan queuedMessage, 1)}
	body := `{"event":"message.received","number":{"phone":"6281"},"message":{"from":"0812","text":"Halo"}}`
	mac := hmac.New(sha256.New, []byte("key"))
	mac.Write([]byte(body))
	for _, valid := range []bool{false, true} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		if valid {
			r.Header.Set("X-Webhook-Signature", fmt.Sprintf("sha256=%x", mac.Sum(nil)))
		}
		w := httptest.NewRecorder()
		a.messageWebhook(w, r)
		if !valid && w.Code != 403 || valid && w.Code != 204 {
			t.Fatal(w.Code)
		}
	}
	if len(a.messageQueue) != 1 || <-a.messageQueue != (queuedMessage{"62812", "Halo"}) {
		t.Fatal("payload")
	}
}
func TestPaymentFlow(t *testing.T) {
	dsn := os.Getenv("KYRA_TEST_DSN")
	if dsn == "" {
		t.Skip("set KYRA_TEST_DSN to a migrated test database")
	}
	db, e := sql.Open("mysql", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	name := fmt.Sprintf("kyra_test_%d", time.Now().UnixNano())
	admin := db
	exec := func(q string) {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE DATABASE " + name)
	defer admin.Exec("DROP DATABASE " + name)
	config, e := mysql.ParseDSN(dsn)
	if e != nil {
		t.Fatal(e)
	}
	config.DBName = name
	db, e = sql.Open("mysql", config.FormatDSN())
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if e = (&App{db: db}).migrate(); e != nil {
		t.Fatal(e)
	}
	exec("INSERT INTO customers(id,phone,memory) VALUES(1,'62812','')")
	exec("INSERT INTO orders(id,customer_id,total) VALUES(1,1,75000)")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p map[string]string
		if json.NewDecoder(r.Body).Decode(&p) != nil {
			t.Error("invalid JSON")
		}
		switch r.URL.Path {
		case "/nicepay/redirect/v2/registration":
			if p["paymethod"] != "00" || !json.Valid([]byte(p["cartData"])) || p["merchanttoken"] != fmt.Sprintf("%x", sha256.Sum256([]byte(p["timestamp"]+"mid"+p["referenceno"]+"75000key"))) {
				t.Error("registration")
			}
			fmt.Fprint(w, `{"resultCd":"0000","tXid":"a+b","paymentURL":"https://example.org/pay?lang=id"}`)
		case "/nicepay/direct/v2/inquiry":
			fmt.Fprintf(w, `{"resultCd":"0000","status":"0","amt":"75000","tXid":"a+b","referenceNo":%q}`, p["referenceNo"])
		case "/api/v1/messages":
			if r.Header.Get("X-API-Key") != "api" || p["from"] != "6281" || p["to"] != "62812" {
				t.Error("gateway")
			}
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer srv.Close()
	a := App{client: srv.Client(), db: db, cfg: Config{MID: "mid", MerchantKey: "key", NPURL: srv.URL, Callback: srv.URL, Notification: srv.URL, WAURL: srv.URL, WAKey: "api", WAFrom: "6281"}}
	link, e := a.createInvoiceForDraft(context.Background(), Customer{ID: 1}, OrderSummary{ID: 1, Total: 75000})
	if e != nil || link != "https://example.org/pay?lang=id&tXid=a%2Bb" {
		t.Fatal(link, e)
	}
	exec("UPDATE orders SET expires_at='2020-01-01'")
	if e = a.expireOrders(); e != nil {
		t.Fatal(e)
	}
	var ref string
	if e = db.QueryRow("SELECT reference_no FROM orders WHERE status='expired'").Scan(&ref); e != nil {
		t.Fatal(e)
	}
	for _, amt := range []string{"1", "75000", "75000"} {
		form := url.Values{"referenceNo": {ref}, "tXid": {"a+b"}, "amt": {amt}, "status": {"0"}, "merchantToken": {fmt.Sprintf("%x", sha256.Sum256([]byte("mida+b"+amt+"key")))}}
		r := httptest.NewRequest("POST", "/", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		a.notification(w, r)
		if amt == "1" && w.Code != 400 || amt != "1" && w.Code != 204 {
			t.Fatal(w.Code)
		}
	}
	var n int
	if e = db.QueryRow("SELECT COUNT(*) FROM conversations JOIN orders USING(customer_id) WHERE status='paid' AND paid_at IS NOT NULL").Scan(&n); e != nil || n != 1 {
		t.Fatal(e, n)
	}
}
