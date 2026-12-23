package executor_test

import (
	"context"
	"os"
	"reflect"
	"testing"
	"time"

	"querylynx/internal/connector"
	"querylynx/internal/schema"
)

// TestPostgresStore checks the online store and its advertising data, one
// database with two schemas. Each reference query names the wrong answer its
// trap leads to.
func TestPostgresStore(t *testing.T) {
	if os.Getenv("QUERYLYNX_STORE_TEST_DSN") == "" {
		t.Skip("QUERYLYNX_STORE_TEST_DSN is unset; see the README quickstart")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	client := dialExecutor(ctx, t, connector.ExecutionPolicy{})

	discovered, err := client.Introspect(ctx, storeConnID)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]string{}
	foreignKeys := map[string][]schema.ForeignKey{}
	for _, table := range discovered.Tables {
		counts[table.Name] = table.RowCountText()
		foreignKeys[table.Name] = table.ForeignKeys
	}
	wantCounts := map[string]string{
		"customers":       "4",
		"orders":          "7",
		"order_items":     "8",
		"refunds":         "3",
		"order_net":       "?", // a view is not counted
		"ads.campaigns":   "4",
		"ads.daily_stats": "5",
		"ads.conversions": "10",
	}
	if !reflect.DeepEqual(counts, wantCounts) {
		t.Fatalf("discovered table counts %v, want %v", counts, wantCounts)
	}
	for table, want := range map[string][]schema.ForeignKey{
		"refunds": {
			{Column: "order_id", RefTable: "order_items", RefColumn: "order_id"},
			{Column: "line_no", RefTable: "order_items", RefColumn: "line_no"},
		},
		"ads.conversions": {
			{Column: "campaign_id", RefTable: "ads.campaigns", RefColumn: "id"},
			{Column: "order_id", RefTable: "orders", RefColumn: "id"},
		},
	} {
		if got := foreignKeys[table]; !reflect.DeepEqual(got, want) {
			t.Errorf("foreign keys of %s = %v, want %v", table, got, want)
		}
	}

	checkReferenceQueries(ctx, t, client, storeConnID, []referenceQuery{
		{
			// Counting pending and cancelled orders would give USD 235 net.
			name:    "net sales per currency",
			query:   `SELECT currency, sum(net) AS net FROM order_net GROUP BY currency ORDER BY currency`,
			columns: []string{"currency", "net"},
			rows:    `[["EUR",45],["JPY",13500],["USD",130]]`,
		},
		{
			// Joining orders to refunds before adding up would count the first
			// order twice: USD 285 gross.
			name: "gross sales and refunds per currency",
			query: `WITH refunded AS (
					SELECT order_id, sum(amount) AS amount FROM refunds GROUP BY order_id
				)
				SELECT o.currency, sum(o.total) AS gross, coalesce(sum(r.amount), 0) AS refunded
				FROM orders o LEFT JOIN refunded r ON r.order_id = o.id
				WHERE o.status IN ('paid', 'shipped')
				GROUP BY o.currency ORDER BY o.currency`,
			columns: []string{"currency", "gross", "refunded"},
			rows:    `[["EUR",130.5,85.5],["JPY",13500,0],["USD",165,35]]`,
		},
		{
			// Joining on order_id alone would charge both refunds of the first
			// order to both of its products: USD 35 each.
			name: "refunds per product and currency",
			query: `SELECT i.sku, o.currency, sum(r.amount) AS refunded
				FROM refunds r
				JOIN order_items i ON i.order_id = r.order_id AND i.line_no = r.line_no
				JOIN orders o ON o.id = r.order_id
				GROUP BY i.sku, o.currency ORDER BY i.sku, o.currency`,
			columns: []string{"sku", "currency", "refunded"},
			rows:    `[["KETTLE","EUR",85.5],["KETTLE","USD",20],["MUG","USD",15]]`,
		},
		{
			name: "customers who never ordered",
			query: `SELECT c.id, c.country FROM customers c
				WHERE NOT EXISTS (SELECT 1 FROM orders o WHERE o.customer_id = c.id)`,
			columns: []string{"id", "country"},
			rows:    `[["c0000000-0000-4000-8000-000000000004","US"]]`,
		},
		{
			// As JSON numbers, all four IDs would read as 120210000000000000.
			name:    "campaign IDs keep every digit",
			query:   `SELECT id, name FROM ads.campaigns WHERE channel = 'display' ORDER BY id`,
			columns: []string{"id", "name"},
			rows:    `[["120210000000000003","Retargeting"],["120210000000000004","Spring launch"]]`,
		},
		{
			// Averaging the daily rates would give Brand search 3.33. Spring
			// launch was never shown, so it has no rate; 0 would be wrong.
			name: "click-through rate per campaign in percent",
			query: `SELECT c.name, round(100.0 * sum(s.clicks) / nullif(sum(s.impressions), 0), 2) AS ctr_percent
				FROM ads.campaigns c JOIN ads.daily_stats s ON s.campaign_id = c.id
				GROUP BY c.id, c.name ORDER BY c.id`,
			columns: []string{"name", "ctr_percent"},
			rows:    `[["Brand search",2.5],["Winter video",0.2],["Retargeting",2],["Spring launch",null]]`,
		},
		{
			// Needs the spend_micros comment for the unit.
			name: "ad spend per channel in dollars",
			query: `SELECT c.channel, sum(s.spend_micros) / 1000000.0 AS spend_usd
				FROM ads.campaigns c JOIN ads.daily_stats s ON s.campaign_id = c.id
				GROUP BY c.channel ORDER BY c.channel`,
			columns: []string{"channel", "spend_usd"},
			rows:    `[["display",5.25],["search",60],["video",40.5]]`,
		},
		{
			// Without the model filter every order counts twice: USD 260 credited
			// for USD 130 of sales.
			name: "net dollar sales per campaign by last click",
			query: `SELECT c.name, sum(n.net) AS net_usd
				FROM ads.conversions v
				JOIN ads.campaigns c ON c.id = v.campaign_id
				JOIN order_net n ON n.order_id = v.order_id
				WHERE v.attribution_model = 'last_click' AND n.currency = 'USD'
				GROUP BY c.id, c.name ORDER BY c.id`,
			columns: []string{"name", "net_usd"},
			rows:    `[["Brand search",85],["Retargeting",45]]`,
		},
	})
}
