package service

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/shopspring/decimal"
)

type MonthlyBillingDailyCost struct {
	Date string  `json:"date"`
	Cost float64 `json:"cost"`
}

type MonthlyBillingUser struct {
	UserId    int                       `json:"user_id"`
	Username  string                    `json:"username"`
	Email     string                    `json:"email"`
	TotalCost float64                   `json:"total_cost"`
	Daily     []MonthlyBillingDailyCost `json:"daily"`
}

// MonthlyBilling is every user's spend in USD, day by day, for one calendar
// month.
type MonthlyBilling struct {
	Month     string               `json:"month"`
	Currency  string               `json:"currency"`
	StartDate string               `json:"start_date"`
	EndDate   string               `json:"end_date"`
	TotalCost float64              `json:"total_cost"`
	Users     []MonthlyBillingUser `json:"users"`
}

// GetMonthlyBilling returns the billing of the calendar month monthStart falls
// in, with days running from midnight to midnight in monthStart's location.
// A day's spend is the quota its consume logs charged minus the quota its
// refund logs returned, so a refund for an earlier day can make it negative.
// Days and users whose spend is zero are left out. Costs are rounded to 8
// decimal places and summed as decimals, so every total equals the sum of its
// parts.
func GetMonthlyBilling(ctx context.Context, monthStart time.Time) (*MonthlyBilling, error) {
	// Administrators can set any quota per unit, and decimal panics on a zero
	// divisor, NaN or an infinity.
	unit := common.QuotaPerUnit
	if unit <= 0 || math.IsNaN(unit) || math.IsInf(unit, 0) {
		return nil, fmt.Errorf("the quota per unit must be a positive number, got %v", unit)
	}
	quotaPerUnit := decimal.NewFromFloat(unit)
	year, month, _ := monthStart.Date()
	location := monthStart.Location()
	days := time.Date(year, month+1, 0, 0, 0, 0, 0, location).Day()

	users := make(map[int]*MonthlyBillingUser)
	totals := make(map[int]decimal.Decimal)
	for day := 1; day <= days; day++ {
		start := time.Date(year, month, day, 0, 0, 0, 0, location)
		end := time.Date(year, month, day+1, 0, 0, 0, 0, location)
		quotas, err := model.SumUserNetQuota(ctx, start.Unix(), end.Unix())
		if err != nil {
			return nil, err
		}
		for userId, quota := range quotas {
			if quota.Quota == 0 {
				continue
			}
			cost := decimal.NewFromInt(quota.Quota).Div(quotaPerUnit).Round(8)
			user, ok := users[userId]
			if !ok {
				user = &MonthlyBillingUser{UserId: userId}
				users[userId] = user
			}
			// Days run in order, so a renamed user keeps the latest name.
			user.Username = quota.Username
			user.Daily = append(user.Daily, MonthlyBillingDailyCost{Date: start.Format(time.DateOnly), Cost: cost.InexactFloat64()})
			totals[userId] = totals[userId].Add(cost)
		}
	}

	ids := make([]int, 0, len(users))
	for userId := range users {
		if !totals[userId].IsZero() {
			ids = append(ids, userId)
		}
	}
	contacts, err := model.GetUserContacts(ctx, ids)
	if err != nil {
		return nil, err
	}

	billing := &MonthlyBilling{
		Month:    monthStart.Format("2006-01"),
		Currency: "USD",
		Users:    make([]MonthlyBillingUser, 0, len(ids)),
	}
	total := decimal.Zero
	for _, userId := range ids {
		user := users[userId]
		if contact, ok := contacts[userId]; ok {
			user.Username = contact.Username
			user.Email = contact.Email
		}
		user.TotalCost = totals[userId].InexactFloat64()
		total = total.Add(totals[userId])
		billing.Users = append(billing.Users, *user)
	}
	slices.SortFunc(billing.Users, func(a, b MonthlyBillingUser) int {
		if order := totals[b.UserId].Cmp(totals[a.UserId]); order != 0 {
			return order
		}
		return cmp.Compare(a.UserId, b.UserId)
	})
	billing.TotalCost = total.InexactFloat64()
	for _, user := range billing.Users {
		first, last := user.Daily[0].Date, user.Daily[len(user.Daily)-1].Date
		if billing.StartDate == "" || first < billing.StartDate {
			billing.StartDate = first
		}
		billing.EndDate = max(billing.EndDate, last)
	}
	return billing, nil
}
