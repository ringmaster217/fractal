package store

// The stored forms of timestamps, durations and dates, which are also what
// package filter compiles literals to.

import (
	"database/sql"
	"fmt"
	"time"

	"google.golang.org/genproto/googleapis/type/date"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Micros is the stored form of a timestamp: microseconds since the Unix epoch,
// or NULL if t is nil.
func Micros(t *timestamppb.Timestamp) sql.NullInt64 {
	if t == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: t.AsTime().UnixMicro(), Valid: true}
}

// Timestamp reverses Micros.
func Timestamp(v sql.NullInt64) *timestamppb.Timestamp {
	if !v.Valid {
		return nil
	}
	return timestamppb.New(time.UnixMicro(v.Int64))
}

// DurationMicros is the stored form of a duration: microseconds, or NULL if d
// is nil.
func DurationMicros(d *durationpb.Duration) sql.NullInt64 {
	if d == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: d.AsDuration().Microseconds(), Valid: true}
}

// Duration reverses DurationMicros.
func Duration(v sql.NullInt64) *durationpb.Duration {
	if !v.Valid {
		return nil
	}
	return durationpb.New(time.Duration(v.Int64) * time.Microsecond)
}

// DateString is the stored form of a date: YYYY-MM-DD, or NULL if d is nil or
// lacks its year, month or day.
func DateString(d *date.Date) sql.NullString {
	if d.GetYear() == 0 || d.GetMonth() == 0 || d.GetDay() == 0 {
		return sql.NullString{}
	}
	return sql.NullString{String: fmt.Sprintf("%04d-%02d-%02d", d.Year, d.Month, d.Day), Valid: true}
}

// Date reverses DateString.
func Date(v sql.NullString) *date.Date {
	if !v.Valid {
		return nil
	}
	t, err := time.Parse(time.DateOnly, v.String)
	if err != nil {
		return nil
	}
	return &date.Date{Year: int32(t.Year()), Month: int32(t.Month()), Day: int32(t.Day())}
}
