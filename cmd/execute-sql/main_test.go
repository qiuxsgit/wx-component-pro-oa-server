package main

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestUpgradeScope(t *testing.T) {
	var order []string
	err := runScripts("../../sqls", func(script string) error {
		if strings.Contains(script, "CREATE TABLE IF NOT EXISTS oa_union_identity") {
			if !strings.Contains(script, "information_schema.columns") || !strings.Contains(script, "ALTER TABLE official_fan ADD COLUMN binding_id BIGINT NULL") {
				t.Fatal("expected repeatable fan binding migration")
			}
			order = append(order, "union-identity")
			return nil
		}
		if strings.Contains(script, "library_meta") {
			if !strings.Contains(script, "information_schema.columns") {
				t.Fatal("library migration must be repeatable")
			}
			order = append(order, "article-library")
			return nil
		}
		if strings.Contains(script, "platform_articles") {
			if !strings.Contains(script, "information_schema.columns") || !strings.Contains(script, "ALTER TABLE official_draft_push ADD COLUMN platform_articles JSON DEFAULT NULL") {
				t.Fatal("push snapshots must preserve old pushes and support repeat deployment")
			}
			order = append(order, "draft-push")
			return nil
		}
		if strings.Contains(script, "storage_cover_uploads") {
			if !strings.Contains(script, "information_schema") || !strings.Contains(script, "uk_storage_media") {
				t.Fatal("storage upgrade must be repeatable and index new references")
			}
			order = append(order, "file-storage")
			return nil
		}
		for _, s := range strings.Split(script, ";") {
			if strings.TrimSpace(s) == "" {
				continue
			}
			if !strings.Contains(s, "CREATE TABLE IF NOT EXISTS official_") || strings.Contains(s, "USE ") {
				t.Fatal("expected idempotent OA table creation only")
			}
			order = append(order, strings.Fields(strings.SplitN(s, "CREATE TABLE IF NOT EXISTS ", 2)[1])[0])
		}
		return nil
	})
	want := []string{"official_mass_settings", "official_mass_batch", "official_fan", "official_fan_tag", "official_fan_log", "official_analytics_day", "official_image_link", "file-storage", "draft-push", "union-identity", "official_topic", "official_content_plan", "article-library"}
	if err != nil || !reflect.DeepEqual(order, want) {
		t.Fatal(order, err)
	}
}

func TestUpgradeStopsAtFailure(t *testing.T) {
	calls := 0
	err := runScripts("../../sqls", func(s string) error {
		calls++
		if calls == 2 {
			return errors.New("test-only database details")
		}
		return nil
	})
	if calls != 2 || err == nil || !strings.Contains(err.Error(), "fans.sql") || strings.Contains(err.Error(), "test-only") {
		t.Fatal(calls, err)
	}
}
