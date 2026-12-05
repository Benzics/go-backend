package kitchen

import (
	"reflect"
	"testing"
	"time"
)

func TestSlugify(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"Mama Put Kitchen", "mama-put-kitchen"},
		{"  Jollof & Suya Spot!  ", "jollof-suya-spot"},
		{"Menu #1 -- Breakfast", "menu-1-breakfast"},
		{"---", "item"},
		{"", "item"},
	}

	for _, tt := range tests {
		if got := Slugify(tt.input); got != tt.want {
			t.Errorf("Slugify(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestKitchenOrderByClause(t *testing.T) {
	tests := []struct {
		field string
		dir   string
		want  string
	}{
		{"", "", "k.id DESC"},
		{"id", "asc", "k.id ASC"},
		{"id", "desc", "k.id DESC"},
		{"name", "asc", "k.name ASC, k.id DESC"},
		{"CITY", "DESC", "k.city DESC, k.id DESC"},
		{"is_active", "asc", "k.is_active ASC, k.id DESC"},
		{"created_at", "desc", "k.created_at DESC, k.id DESC"},
		{"slug; DROP TABLE kitchens;--", "asc", "k.id DESC"},
		{"name", "asc; DROP TABLE kitchens;--", "k.id DESC"},
	}

	for _, tt := range tests {
		if got := kitchenOrderByClause(tt.field, tt.dir); got != tt.want {
			t.Errorf("kitchenOrderByClause(%q, %q) = %q, want %q", tt.field, tt.dir, got, tt.want)
		}
	}
}

func TestLikePatternEscapesWildcards(t *testing.T) {
	got := likePattern(`100%_test\kitchen`)
	want := `%100\%\_test\\kitchen%`
	if got != want {
		t.Fatalf("likePattern = %q, want %q", got, want)
	}
}

func TestBuildKitchenUpdateClauses(t *testing.T) {
	strPtr := func(s string) *string { return &s }
	boolPtr := func(b bool) *bool { return &b }
	int64Ptr := func(n int64) *int64 { return &n }

	lat := "6.42810000"
	clauses, args := buildKitchenUpdateClauses(UpdateParams{
		UserID:      int64Ptr(5),
		Name:        strPtr("New Kitchen"),
		Description: NullableField[string]{Set: true, Value: nil},
		Latitude:    NullableField[string]{Set: true, Value: &lat},
		IsActive:    boolPtr(false),
	})

	wantClauses := []string{
		"user_id = $1",
		"name = $2",
		"description = $3",
		"latitude = $4::numeric",
		"is_active = $5",
	}
	if !reflect.DeepEqual(clauses, wantClauses) {
		t.Fatalf("clauses = %v, want %v", clauses, wantClauses)
	}
	if len(args) != 5 {
		t.Fatalf("len(args) = %d, want 5", len(args))
	}
}

func TestBuildProductUpdateClauses(t *testing.T) {
	strPtr := func(s string) *string { return &s }
	boolPtr := func(b bool) *bool { return &b }
	img := "storage/products/pic.png"

	clauses, args := buildProductUpdateClauses(UpdateProductParams{
		Name:        strPtr("Jollof Rice"),
		Price:       strPtr("2500.00"),
		Image1URL:   NullableField[string]{Set: true, Value: &img},
		Image2URL:   NullableField[string]{Set: true, Value: nil},
		IsAvailable: boolPtr(false),
	})

	wantClauses := []string{
		"name = $1",
		"price = $2::numeric",
		"image_1_url = $3",
		"image_2_url = $4",
		"is_available = $5",
	}
	if !reflect.DeepEqual(clauses, wantClauses) {
		t.Fatalf("clauses = %v, want %v", clauses, wantClauses)
	}
	if len(args) != 5 {
		t.Fatalf("len(args) = %d, want 5", len(args))
	}
}

func TestDiffKitchenAudit(t *testing.T) {
	cityOld := "Lagos"
	cityNew := "Abuja"
	before := &Kitchen{ID: 1, UserID: 2, Name: "Old", Address: "1 Main St", City: &cityOld, IsActive: true}
	after := &Kitchen{ID: 1, UserID: 2, Name: "New", Address: "1 Main St", City: &cityNew, IsActive: false}

	oldVals, newVals := diffKitchenAudit(before, after)
	wantOld := map[string]any{"name": "Old", "city": "Lagos", "is_active": true}
	wantNew := map[string]any{"name": "New", "city": "Abuja", "is_active": false}

	if !reflect.DeepEqual(oldVals, wantOld) {
		t.Fatalf("oldValues = %#v, want %#v", oldVals, wantOld)
	}
	if !reflect.DeepEqual(newVals, wantNew) {
		t.Fatalf("newValues = %#v, want %#v", newVals, wantNew)
	}
}

func TestDeduplicateIDs(t *testing.T) {
	got := deduplicateIDs([]int64{3, 1, 3, 0, -2, 2, 1})
	want := []int64{3, 1, 2}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("deduplicateIDs = %v, want %v", got, want)
	}
}

func TestKitchenIsProfileComplete(t *testing.T) {
	now := time.Now().UTC()
	var nilKitchen *Kitchen
	if nilKitchen.IsProfileComplete() {
		t.Fatal("nil kitchen should not report profile complete")
	}
	if (&Kitchen{}).IsProfileComplete() {
		t.Fatal("kitchen without profile_completed_at should not report profile complete")
	}
	if !(&Kitchen{ProfileCompletedAt: &now}).IsProfileComplete() {
		t.Fatal("kitchen with profile_completed_at should report profile complete")
	}
}

func TestBuildKitchenUpdateClausesWithProfileCompleted(t *testing.T) {
	name := "Mama Put"
	address := "14 Admiralty Way"
	clauses, args := buildKitchenUpdateClauses(UpdateParams{
		Name:                 &name,
		Address:              &address,
		MarkProfileCompleted: true,
	})

	wantClauses := []string{
		"name = $1",
		"address = $2",
		"profile_completed_at = COALESCE(profile_completed_at, NOW())",
	}
	if !reflect.DeepEqual(clauses, wantClauses) {
		t.Fatalf("clauses = %v, want %v", clauses, wantClauses)
	}
	if len(args) != 2 {
		t.Fatalf("len(args) = %d, want 2", len(args))
	}
}

func TestReplacedPhotoPaths(t *testing.T) {
	strPtr := func(s string) *string { return &s }

	before := &Kitchen{
		CoverPhoto:   strPtr("storage/kitchens/covers/old.jpg"),
		ProfilePhoto: strPtr("storage/kitchens/profiles/old.jpg"),
	}
	after := &Kitchen{
		CoverPhoto:   strPtr("storage/kitchens/covers/new.jpg"),
		ProfilePhoto: strPtr("storage/kitchens/profiles/old.jpg"),
	}

	got := replacedPhotoPaths(before, after)
	want := []string{"storage/kitchens/covers/old.jpg"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("replacedPhotoPaths = %v, want %v", got, want)
	}

	cleared := &Kitchen{}
	got = replacedPhotoPaths(before, cleared)
	want = []string{"storage/kitchens/covers/old.jpg", "storage/kitchens/profiles/old.jpg"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("replacedPhotoPaths(cleared) = %v, want %v", got, want)
	}
}

func TestKitchenIsPayoutComplete(t *testing.T) {
	now := time.Now().UTC()
	var nilKitchen *Kitchen
	if nilKitchen.IsPayoutComplete() {
		t.Fatal("nil kitchen should not report payout complete")
	}
	if (&Kitchen{}).IsPayoutComplete() {
		t.Fatal("kitchen without payout_completed_at should not report payout complete")
	}
	if !(&Kitchen{PayoutCompletedAt: &now}).IsPayoutComplete() {
		t.Fatal("kitchen with payout_completed_at should report payout complete")
	}
}

func TestBuildKitchenUpdateClausesWithPayout(t *testing.T) {
	bankName := "GTBank"
	accountName := "Mama Put Bistro"
	accountNumber := "0123456789"
	clauses, args := buildKitchenUpdateClauses(UpdateParams{
		BankName:            NullableField[string]{Set: true, Value: &bankName},
		BankAccountName:     NullableField[string]{Set: true, Value: &accountName},
		BankAccountNumber:   NullableField[string]{Set: true, Value: &accountNumber},
		MarkPayoutCompleted: true,
	})

	wantClauses := []string{
		"bank_name = $1",
		"bank_account_name = $2",
		"bank_account_number = $3",
		"payout_completed_at = COALESCE(payout_completed_at, NOW())",
	}
	if !reflect.DeepEqual(clauses, wantClauses) {
		t.Fatalf("clauses = %v, want %v", clauses, wantClauses)
	}
	if len(args) != 3 {
		t.Fatalf("len(args) = %d, want 3", len(args))
	}
}

func TestDiffKitchenAuditMasksAccountNumber(t *testing.T) {
	bankName := "Access Bank"
	accountName := "Ada's Kitchen"
	accountNumber := "0123456789"
	before := &Kitchen{ID: 1, UserID: 2, Name: "Ada's Kitchen", Address: "1 Main St", IsActive: true}
	after := &Kitchen{
		ID:                1,
		UserID:            2,
		Name:              "Ada's Kitchen",
		Address:           "1 Main St",
		IsActive:          true,
		BankName:          &bankName,
		BankAccountName:   &accountName,
		BankAccountNumber: &accountNumber,
	}

	oldVals, newVals := diffKitchenAudit(before, after)
	wantOld := map[string]any{
		"bank_name":           nil,
		"bank_account_name":   nil,
		"bank_account_number": nil,
	}
	wantNew := map[string]any{
		"bank_name":           "Access Bank",
		"bank_account_name":   "Ada's Kitchen",
		"bank_account_number": "******6789",
	}

	if !reflect.DeepEqual(oldVals, wantOld) {
		t.Fatalf("oldValues = %#v, want %#v", oldVals, wantOld)
	}
	if !reflect.DeepEqual(newVals, wantNew) {
		t.Fatalf("newValues = %#v, want %#v", newVals, wantNew)
	}
}
