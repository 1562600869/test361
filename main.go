package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

type AuctionType string

const (
	EnglishAuction AuctionType = "english"
	DutchAuction   AuctionType = "dutch"
)

type User struct {
	ID          int64     `json:"id"`
	Username    string    `json:"username"`
	Password    string    `json:"password,omitempty"`
	Deposit     float64   `json:"deposit"`
	IsQualified bool      `json:"is_qualified"`
	CreatedAt   time.Time `json:"created_at"`
}

type Auction struct {
	ID          int64       `json:"id"`
	Name        string      `json:"name"`
	StartTime   time.Time   `json:"start_time"`
	EndTime     time.Time   `json:"end_time"`
	Client      string      `json:"client"`
	AuctionType AuctionType `json:"auction_type"`
	Status      string      `json:"status"`
	CreatedAt   time.Time   `json:"created_at"`
}

type Item struct {
	ID              int64     `json:"id"`
	AuctionID       int64     `json:"auction_id"`
	Name            string    `json:"name"`
	Description     string    `json:"description"`
	EstMinPrice     float64   `json:"est_min_price"`
	EstMaxPrice     float64   `json:"est_max_price"`
	StartPrice      float64   `json:"start_price"`
	BidIncrement    float64   `json:"bid_increment"`
	ReservePrice    float64   `json:"reserve_price"`
	ImageURL        string    `json:"image_url"`
	CurrentPrice    float64   `json:"current_price"`
	CurrentBidderID int64     `json:"current_bidder_id"`
	Status          string    `json:"status"`
	DecrementRate   float64   `json:"decrement_rate"`
	CreatedAt       time.Time `json:"created_at"`
}

type Bid struct {
	ID         int64     `json:"id"`
	ItemID     int64     `json:"item_id"`
	UserID     int64     `json:"user_id"`
	Username   string    `json:"username"`
	BidPrice   float64   `json:"bid_price"`
	BidTime    time.Time `json:"bid_time"`
	IsAccepted bool      `json:"is_accepted"`
}

type Transaction struct {
	ID          int64     `json:"id"`
	ItemID      int64     `json:"item_id"`
	UserID      int64     `json:"user_id"`
	Username    string    `json:"username"`
	FinalPrice  float64   `json:"final_price"`
	CompletedAt time.Time `json:"completed_at"`
}

var (
	db         *sql.DB
	tmpl       *template.Template
	priceMu    sync.Mutex
	settleOnce sync.Once
)

func main() {
	var err error
	db, err = sql.Open("sqlite3", "./auction.db")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	initDB()

	go startSettlementManager()

	tmpl = template.Must(template.ParseGlob("templates/*.html"))

	http.HandleFunc("/", indexHandler)
	http.HandleFunc("/register", registerHandler)
	http.HandleFunc("/login", loginHandler)
	http.HandleFunc("/logout", logoutHandler)
	http.HandleFunc("/auctions", auctionsHandler)
	http.HandleFunc("/auction/create", createAuctionHandler)
	http.HandleFunc("/auction/", auctionDetailHandler)
	http.HandleFunc("/item/create", createItemHandler)
	http.HandleFunc("/item/", itemDetailHandler)
	http.HandleFunc("/bid", bidHandler)
	http.HandleFunc("/api/item/", apiItemHandler)
	http.HandleFunc("/api/bids/", apiBidsHandler)
	http.HandleFunc("/api/auctions/", apiAuctionsHandler)
	http.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.Dir("static"))))

	log.Println("Server starting on :8080")
	log.Fatal(http.ListenAndServe(":8080", nil))
}

func initDB() {
	sqlStmt := `
	CREATE TABLE IF NOT EXISTS users (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		username TEXT UNIQUE NOT NULL,
		password TEXT NOT NULL,
		deposit REAL DEFAULT 0,
		is_qualified INTEGER DEFAULT 0,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS auctions (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		start_time DATETIME NOT NULL,
		end_time DATETIME NOT NULL,
		client TEXT NOT NULL,
		auction_type TEXT NOT NULL,
		status TEXT DEFAULT 'pending',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS items (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		auction_id INTEGER NOT NULL,
		name TEXT NOT NULL,
		description TEXT,
		est_min_price REAL NOT NULL,
		est_max_price REAL NOT NULL,
		start_price REAL NOT NULL,
		bid_increment REAL NOT NULL,
		reserve_price REAL NOT NULL,
		image_url TEXT,
		current_price REAL NOT NULL,
		current_bidder_id INTEGER DEFAULT 0,
		status TEXT DEFAULT 'pending',
		decrement_rate REAL DEFAULT 0,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY (auction_id) REFERENCES auctions(id)
	);

	CREATE TABLE IF NOT EXISTS bids (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		item_id INTEGER NOT NULL,
		user_id INTEGER NOT NULL,
		bid_price REAL NOT NULL,
		bid_time DATETIME DEFAULT CURRENT_TIMESTAMP,
		is_accepted INTEGER DEFAULT 1,
		FOREIGN KEY (item_id) REFERENCES items(id),
		FOREIGN KEY (user_id) REFERENCES users(id)
	);

	CREATE TABLE IF NOT EXISTS transactions (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		item_id INTEGER NOT NULL,
		user_id INTEGER NOT NULL,
		final_price REAL NOT NULL,
		completed_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY (item_id) REFERENCES items(id),
		FOREIGN KEY (user_id) REFERENCES users(id)
	);
	`
	_, err := db.Exec(sqlStmt)
	if err != nil {
		log.Fatalf("%q: %s\n", err, sqlStmt)
	}
}

func getCurrentPrice(itemID int64) (float64, error) {
	var currentPrice float64
	var auctionType string
	var startTime string
	var startPrice, decrementRate, reservePrice float64
	var itemStatus string

	err := db.QueryRow(`SELECT i.start_price, i.decrement_rate, i.reserve_price, i.status, i.current_price, a.auction_type, a.start_time
		FROM items i JOIN auctions a ON i.auction_id = a.id WHERE i.id=?`, itemID).
		Scan(&startPrice, &decrementRate, &reservePrice, &itemStatus, &currentPrice, &auctionType, &startTime)
	if err != nil {
		return 0, err
	}

	if auctionType == string(DutchAuction) && (itemStatus == "pending" || itemStatus == "active") {
		st, err := time.Parse("2006-01-02 15:04:05", startTime)
		if err != nil {
			return currentPrice, nil
		}
		now := time.Now()
		if now.After(st) {
			minutesElapsed := int(now.Sub(st).Minutes())
			dynamicPrice := startPrice - float64(minutesElapsed)*decrementRate
			if dynamicPrice < reservePrice {
				dynamicPrice = reservePrice
			}
			if dynamicPrice < 0 {
				dynamicPrice = 0
			}
			return dynamicPrice, nil
		}
	}

	return currentPrice, nil
}

func indexHandler(w http.ResponseWriter, r *http.Request) {
	user := getCurrentUser(r)
	rows, err := db.Query("SELECT id, name, start_time, end_time, client, auction_type, status FROM auctions ORDER BY created_at DESC")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var auctions []Auction
	for rows.Next() {
		var a Auction
		var startTime, endTime string
		err := rows.Scan(&a.ID, &a.Name, &startTime, &endTime, &a.Client, &a.AuctionType, &a.Status)
		if err != nil {
			continue
		}
		a.StartTime, _ = time.Parse("2006-01-02 15:04:05", startTime)
		a.EndTime, _ = time.Parse("2006-01-02 15:04:05", endTime)
		auctions = append(auctions, a)
	}

	tmpl.ExecuteTemplate(w, "index.html", map[string]interface{}{
		"User":     user,
		"Auctions": auctions,
	})
}

func registerHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		username := r.FormValue("username")
		password := r.FormValue("password")
		deposit, _ := strconv.ParseFloat(r.FormValue("deposit"), 64)

		if deposit < 100 {
			tmpl.ExecuteTemplate(w, "register.html", map[string]interface{}{
				"Error": "保证金至少需要100元",
			})
			return
		}

		_, err := db.Exec("INSERT INTO users (username, password, deposit, is_qualified) VALUES (?, ?, ?, 1)",
			username, password, deposit)
		if err != nil {
			tmpl.ExecuteTemplate(w, "register.html", map[string]interface{}{
				"Error": "用户名已存在",
			})
			return
		}

		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	tmpl.ExecuteTemplate(w, "register.html", nil)
}

func loginHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		username := r.FormValue("username")
		password := r.FormValue("password")

		var user User
		err := db.QueryRow("SELECT id, username, deposit, is_qualified FROM users WHERE username=? AND password=?",
			username, password).Scan(&user.ID, &user.Username, &user.Deposit, &user.IsQualified)
		if err != nil {
			tmpl.ExecuteTemplate(w, "login.html", map[string]interface{}{
				"Error": "用户名或密码错误",
			})
			return
		}

		http.SetCookie(w, &http.Cookie{
			Name:    "user_id",
			Value:   strconv.FormatInt(user.ID, 10),
			Expires: time.Now().Add(24 * time.Hour),
		})
		http.SetCookie(w, &http.Cookie{
			Name:    "username",
			Value:   user.Username,
			Expires: time.Now().Add(24 * time.Hour),
		})

		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	tmpl.ExecuteTemplate(w, "login.html", nil)
}

func logoutHandler(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:   "user_id",
		Value:  "",
		MaxAge: -1,
	})
	http.SetCookie(w, &http.Cookie{
		Name:   "username",
		Value:  "",
		MaxAge: -1,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func getCurrentUser(r *http.Request) *User {
	userIDCookie, err := r.Cookie("user_id")
	if err != nil {
		return nil
	}
	usernameCookie, err := r.Cookie("username")
	if err != nil {
		return nil
	}

	userID, _ := strconv.ParseInt(userIDCookie.Value, 10, 64)
	var user User
	err = db.QueryRow("SELECT id, username, deposit, is_qualified FROM users WHERE id=?", userID).
		Scan(&user.ID, &user.Username, &user.Deposit, &user.IsQualified)
	if err != nil {
		return nil
	}
	user.Username = usernameCookie.Value
	return &user
}

func auctionsHandler(w http.ResponseWriter, r *http.Request) {
	user := getCurrentUser(r)
	tmpl.ExecuteTemplate(w, "create_auction.html", map[string]interface{}{
		"User": user,
	})
}

func createAuctionHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		name := r.FormValue("name")
		startTime := r.FormValue("start_time")
		endTime := r.FormValue("end_time")
		client := r.FormValue("client")
		auctionType := r.FormValue("auction_type")

		st, _ := time.Parse("2006-01-02T15:04", startTime)
		et, _ := time.Parse("2006-01-02T15:04", endTime)

		result, err := db.Exec("INSERT INTO auctions (name, start_time, end_time, client, auction_type, status) VALUES (?, ?, ?, ?, ?, 'pending')",
			name, st.Format("2006-01-02 15:04:05"), et.Format("2006-01-02 15:04:05"), client, auctionType)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		auctionID, _ := result.LastInsertId()
		http.Redirect(w, r, fmt.Sprintf("/auction/%d", auctionID), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/auctions", http.StatusSeeOther)
}

func auctionDetailHandler(w http.ResponseWriter, r *http.Request) {
	user := getCurrentUser(r)
	pathParts := strings.Split(r.URL.Path, "/")
	if len(pathParts) < 3 {
		http.NotFound(w, r)
		return
	}

	auctionID, _ := strconv.ParseInt(pathParts[2], 10, 64)

	var auction Auction
	var startTime, endTime string
	err := db.QueryRow("SELECT id, name, start_time, end_time, client, auction_type, status FROM auctions WHERE id=?", auctionID).
		Scan(&auction.ID, &auction.Name, &startTime, &endTime, &auction.Client, &auction.AuctionType, &auction.Status)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	auction.StartTime, _ = time.Parse("2006-01-02 15:04:05", startTime)
	auction.EndTime, _ = time.Parse("2006-01-02 15:04:05", endTime)

	now := time.Now()
	if auction.Status == "pending" && now.After(auction.StartTime) {
		db.Exec("UPDATE auctions SET status='active' WHERE id=?", auctionID)
		auction.Status = "active"
	}
	if auction.Status == "active" && now.After(auction.EndTime) {
		db.Exec("UPDATE auctions SET status='ended' WHERE id=?", auctionID)
		auction.Status = "ended"
	}

	rows, err := db.Query(`SELECT i.id, i.auction_id, i.name, i.description, i.est_min_price, i.est_max_price, 
		i.start_price, i.bid_increment, i.reserve_price, i.image_url, i.current_price, i.current_bidder_id, 
		i.status, i.decrement_rate, a.auction_type, a.start_time
		FROM items i JOIN auctions a ON i.auction_id = a.id WHERE i.auction_id=?`, auctionID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var items []Item
	for rows.Next() {
		var item Item
		var auctionType, auctionStartTime string
		err := rows.Scan(&item.ID, &item.AuctionID, &item.Name, &item.Description, &item.EstMinPrice, &item.EstMaxPrice,
			&item.StartPrice, &item.BidIncrement, &item.ReservePrice, &item.ImageURL, &item.CurrentPrice, &item.CurrentBidderID,
			&item.Status, &item.DecrementRate, &auctionType, &auctionStartTime)
		if err != nil {
			continue
		}

		if auctionType == string(DutchAuction) && (item.Status == "pending" || item.Status == "active") {
			st, _ := time.Parse("2006-01-02 15:04:05", auctionStartTime)
			if now.After(st) {
				minutesElapsed := int(now.Sub(st).Minutes())
				dynamicPrice := item.StartPrice - float64(minutesElapsed)*item.DecrementRate
				if dynamicPrice < item.ReservePrice {
					dynamicPrice = item.ReservePrice
				}
				if dynamicPrice >= 0 {
					item.CurrentPrice = dynamicPrice
				}
			}
		}

		items = append(items, item)
	}

	tmpl.ExecuteTemplate(w, "auction_detail.html", map[string]interface{}{
		"User":    user,
		"Auction": auction,
		"Items":   items,
	})
}

func createItemHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		auctionID, _ := strconv.ParseInt(r.FormValue("auction_id"), 10, 64)
		name := r.FormValue("name")
		description := r.FormValue("description")
		estMinPrice, _ := strconv.ParseFloat(r.FormValue("est_min_price"), 64)
		estMaxPrice, _ := strconv.ParseFloat(r.FormValue("est_max_price"), 64)
		startPrice, _ := strconv.ParseFloat(r.FormValue("start_price"), 64)
		bidIncrement, _ := strconv.ParseFloat(r.FormValue("bid_increment"), 64)
		reservePrice, _ := strconv.ParseFloat(r.FormValue("reserve_price"), 64)
		imageURL := r.FormValue("image_url")
		decrementRate, _ := strconv.ParseFloat(r.FormValue("decrement_rate"), 64)

		_, err := db.Exec("INSERT INTO items (auction_id, name, description, est_min_price, est_max_price, start_price, bid_increment, reserve_price, image_url, current_price, decrement_rate) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
			auctionID, name, description, estMinPrice, estMaxPrice, startPrice, bidIncrement, reservePrice, imageURL, startPrice, decrementRate)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		http.Redirect(w, r, fmt.Sprintf("/auction/%d", auctionID), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func itemDetailHandler(w http.ResponseWriter, r *http.Request) {
	user := getCurrentUser(r)
	pathParts := strings.Split(r.URL.Path, "/")
	if len(pathParts) < 3 {
		http.NotFound(w, r)
		return
	}

	itemID, _ := strconv.ParseInt(pathParts[2], 10, 64)

	var item Item
	var auctionType, auctionStartTime string
	err := db.QueryRow(`SELECT i.id, i.auction_id, i.name, i.description, i.est_min_price, i.est_max_price, 
		i.start_price, i.bid_increment, i.reserve_price, i.image_url, i.current_price, i.current_bidder_id, 
		i.status, i.decrement_rate, a.auction_type, a.start_time, a.name, a.status
		FROM items i JOIN auctions a ON i.auction_id = a.id WHERE i.id=?`, itemID).
		Scan(&item.ID, &item.AuctionID, &item.Name, &item.Description, &item.EstMinPrice, &item.EstMaxPrice,
			&item.StartPrice, &item.BidIncrement, &item.ReservePrice, &item.ImageURL, &item.CurrentPrice,
			&item.CurrentBidderID, &item.Status, &item.DecrementRate, &auctionType, &auctionStartTime, &item.CreatedAt, &item.Status)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	now := time.Now()
	if auctionType == string(DutchAuction) && (item.Status == "pending" || item.Status == "active") {
		st, _ := time.Parse("2006-01-02 15:04:05", auctionStartTime)
		if now.After(st) {
			minutesElapsed := int(now.Sub(st).Minutes())
			dynamicPrice := item.StartPrice - float64(minutesElapsed)*item.DecrementRate
			if dynamicPrice < item.ReservePrice {
				dynamicPrice = item.ReservePrice
			}
			if dynamicPrice >= 0 {
				item.CurrentPrice = dynamicPrice
			}
		}
	}

	rows, err := db.Query(`SELECT b.id, b.item_id, b.user_id, b.bid_price, b.bid_time, b.is_accepted, u.username 
		FROM bids b JOIN users u ON b.user_id = u.id WHERE b.item_id=? ORDER BY b.bid_time DESC`, itemID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var bids []Bid
	for rows.Next() {
		var bid Bid
		var bidTime string
		err := rows.Scan(&bid.ID, &bid.ItemID, &bid.UserID, &bid.BidPrice, &bidTime, &bid.IsAccepted, &bid.Username)
		if err != nil {
			continue
		}
		bid.BidTime, _ = time.Parse("2006-01-02 15:04:05", bidTime)
		bids = append(bids, bid)
	}

	var currentBidder string
	if item.CurrentBidderID > 0 {
		db.QueryRow("SELECT username FROM users WHERE id=?", item.CurrentBidderID).Scan(&currentBidder)
	}

	tmpl.ExecuteTemplate(w, "item_detail.html", map[string]interface{}{
		"User":          user,
		"Item":          item,
		"Bids":          bids,
		"CurrentBidder": currentBidder,
	})
}

func bidHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	user := getCurrentUser(r)
	if user == nil {
		http.Error(w, "请先登录", http.StatusUnauthorized)
		return
	}

	if !user.IsQualified {
		http.Error(w, "请先缴纳保证金获得竞拍资格", http.StatusBadRequest)
		return
	}

	itemID, _ := strconv.ParseInt(r.FormValue("item_id"), 10, 64)
	bidPrice, _ := strconv.ParseFloat(r.FormValue("bid_price"), 64)

	priceMu.Lock()
	defer priceMu.Unlock()

	var item Item
	var auctionType AuctionType
	var auctionStatus, auctionStartTime string
	err := db.QueryRow(`SELECT i.id, i.auction_id, i.current_price, i.bid_increment, i.reserve_price, 
		i.status, i.start_price, i.decrement_rate, a.auction_type, a.status, a.start_time
		FROM items i JOIN auctions a ON i.auction_id = a.id WHERE i.id=?`, itemID).
		Scan(&item.ID, &item.AuctionID, &item.CurrentPrice, &item.BidIncrement, &item.ReservePrice,
			&item.Status, &item.StartPrice, &item.DecrementRate, &auctionType, &auctionStatus, &auctionStartTime)
	if err != nil {
		http.Error(w, "拍品不存在", http.StatusNotFound)
		return
	}

	if auctionStatus != "active" {
		http.Error(w, "拍卖场未开始或已结束", http.StatusBadRequest)
		return
	}

	if item.Status != "pending" && item.Status != "active" {
		http.Error(w, "该拍品已结束拍卖", http.StatusBadRequest)
		return
	}

	if auctionType == EnglishAuction {
		minBid := item.CurrentPrice + item.BidIncrement
		if item.CurrentPrice == item.StartPrice {
			minBid = item.StartPrice
		}
		if bidPrice < minBid {
			http.Error(w, fmt.Sprintf("出价必须至少为 %.2f 元", minBid), http.StatusBadRequest)
			return
		}

		var result sql.Result
		if item.CurrentPrice == item.StartPrice {
			result, err = db.Exec("UPDATE items SET current_price=?, current_bidder_id=?, status='active' WHERE id=? AND start_price <= ?",
				bidPrice, user.ID, itemID, bidPrice)
		} else {
			result, err = db.Exec("UPDATE items SET current_price=?, current_bidder_id=?, status='active' WHERE id=? AND current_price + bid_increment <= ?",
				bidPrice, user.ID, itemID, bidPrice)
		}

		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		rowsAffected, _ := result.RowsAffected()
		if rowsAffected == 0 {
			http.Error(w, "出价已被超越，请重新出价", http.StatusBadRequest)
			return
		}

		_, err = db.Exec("INSERT INTO bids (item_id, user_id, bid_price) VALUES (?, ?, ?)",
			itemID, user.ID, bidPrice)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

	} else if auctionType == DutchAuction {
		currentPrice, err := getCurrentPrice(itemID)
		if err != nil {
			http.Error(w, "获取当前价格失败", http.StatusInternalServerError)
			return
		}

		if bidPrice < currentPrice {
			http.Error(w, fmt.Sprintf("荷兰式拍卖出价不能低于当前价格 %.2f 元", currentPrice), http.StatusBadRequest)
			return
		}

		_, err = db.Exec("UPDATE items SET current_price=?, current_bidder_id=?, status='sold' WHERE id=?",
			currentPrice, user.ID, itemID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		_, err = db.Exec("INSERT INTO bids (item_id, user_id, bid_price) VALUES (?, ?, ?)",
			itemID, user.ID, currentPrice)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		_, err = db.Exec("INSERT INTO transactions (item_id, user_id, final_price) VALUES (?, ?, ?)",
			itemID, user.ID, currentPrice)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}

	http.Redirect(w, r, fmt.Sprintf("/item/%d", itemID), http.StatusSeeOther)
}

func apiItemHandler(w http.ResponseWriter, r *http.Request) {
	pathParts := strings.Split(r.URL.Path, "/")
	if len(pathParts) < 4 {
		http.NotFound(w, r)
		return
	}

	itemID, _ := strconv.ParseInt(pathParts[3], 10, 64)

	var item Item
	var auctionType, auctionStartTime string
	err := db.QueryRow(`SELECT i.id, i.current_price, i.current_bidder_id, i.status, i.start_price, 
		i.decrement_rate, i.reserve_price, a.auction_type, a.start_time
		FROM items i JOIN auctions a ON i.auction_id = a.id WHERE i.id=?`, itemID).
		Scan(&item.ID, &item.CurrentPrice, &item.CurrentBidderID, &item.Status,
			&item.StartPrice, &item.DecrementRate, &item.ReservePrice, &auctionType, &auctionStartTime)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	now := time.Now()
	if auctionType == string(DutchAuction) && (item.Status == "pending" || item.Status == "active") {
		st, _ := time.Parse("2006-01-02 15:04:05", auctionStartTime)
		if now.After(st) {
			minutesElapsed := int(now.Sub(st).Minutes())
			dynamicPrice := item.StartPrice - float64(minutesElapsed)*item.DecrementRate
			if dynamicPrice < item.ReservePrice {
				dynamicPrice = item.ReservePrice
			}
			if dynamicPrice >= 0 {
				item.CurrentPrice = dynamicPrice
			}
		}
	}

	var currentBidder string
	if item.CurrentBidderID > 0 {
		db.QueryRow("SELECT username FROM users WHERE id=?", item.CurrentBidderID).Scan(&currentBidder)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"current_price":  item.CurrentPrice,
		"current_bidder": currentBidder,
		"status":         item.Status,
	})
}

func apiBidsHandler(w http.ResponseWriter, r *http.Request) {
	pathParts := strings.Split(r.URL.Path, "/")
	if len(pathParts) < 4 {
		http.NotFound(w, r)
		return
	}

	itemID, _ := strconv.ParseInt(pathParts[3], 10, 64)

	rows, err := db.Query(`SELECT b.id, b.item_id, b.user_id, b.bid_price, b.bid_time, u.username 
		FROM bids b JOIN users u ON b.user_id = u.id WHERE b.item_id=? ORDER BY b.bid_time DESC LIMIT 10`, itemID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var bids []map[string]interface{}
	for rows.Next() {
		var bidPrice float64
		var bidTime, username string
		err := rows.Scan(&struct{}{}, &struct{}{}, &struct{}{}, &bidPrice, &bidTime, &username)
		if err != nil {
			continue
		}
		bids = append(bids, map[string]interface{}{
			"bid_price": bidPrice,
			"bid_time":  bidTime,
			"username":  username,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(bids)
}

func apiAuctionsHandler(w http.ResponseWriter, r *http.Request) {
	rows, err := db.Query("SELECT id, name, status FROM auctions ORDER BY created_at DESC")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var auctions []map[string]interface{}
	for rows.Next() {
		var id int64
		var name, status string
		err := rows.Scan(&id, &name, &status)
		if err != nil {
			continue
		}
		auctions = append(auctions, map[string]interface{}{
			"id":     id,
			"name":   name,
			"status": status,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(auctions)
}

func startSettlementManager() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for range ticker.C {
		settleExpiredItems()
	}
}

func settleExpiredItems() {
	priceMu.Lock()
	defer priceMu.Unlock()

	rows, err := db.Query(`SELECT i.id, i.auction_id, i.current_price, i.current_bidder_id, i.status, 
		i.start_price, i.bid_increment, i.reserve_price, i.decrement_rate, 
		a.auction_type, a.start_time, a.end_time
		FROM items i JOIN auctions a ON i.auction_id = a.id 
		WHERE i.status IN ('pending', 'active') AND a.end_time <= datetime('now') 
		ORDER BY a.end_time ASC LIMIT 10`)
	if err != nil {
		log.Println("Error querying expired items:", err)
		return
	}
	defer rows.Close()

	now := time.Now()
	for rows.Next() {
		var itemID, auctionID, currentBidderID int64
		var currentPrice, startPrice, bidIncrement, reservePrice, decrementRate float64
		var itemStatus, auctionType, startTime, endTime string

		err := rows.Scan(&itemID, &auctionID, &currentPrice, &currentBidderID, &itemStatus,
			&startPrice, &bidIncrement, &reservePrice, &decrementRate, &auctionType, &startTime, &endTime)
		if err != nil {
			continue
		}

		if auctionType == string(DutchAuction) {
			st, _ := time.Parse("2006-01-02 15:04:05", startTime)
			et, _ := time.Parse("2006-01-02 15:04:05", endTime)
			if now.After(st) {
				minutesElapsed := int(et.Sub(st).Minutes())
				finalPrice := startPrice - float64(minutesElapsed)*decrementRate
				if finalPrice < reservePrice {
					finalPrice = reservePrice
				}
				currentPrice = finalPrice
			}
		}

		if currentBidderID > 0 && currentPrice >= reservePrice {
			_, err = db.Exec("UPDATE items SET status='sold' WHERE id=?", itemID)
			if err != nil {
				log.Println("Error updating item status:", err)
				continue
			}

			_, err = db.Exec("INSERT OR IGNORE INTO transactions (item_id, user_id, final_price) VALUES (?, ?, ?)",
				itemID, currentBidderID, currentPrice)
			if err != nil {
				log.Println("Error creating transaction:", err)
			}
		} else {
			_, err = db.Exec("UPDATE items SET status='unsold' WHERE id=?", itemID)
			if err != nil {
				log.Println("Error updating item status to unsold:", err)
			}
		}
	}

	_, err = db.Exec("UPDATE auctions SET status='ended' WHERE status='active' AND end_time <= datetime('now')")
	if err != nil {
		log.Println("Error updating auction statuses:", err)
	}
}
