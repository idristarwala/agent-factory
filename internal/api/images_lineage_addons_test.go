package api_test

import (
	"testing"
)

const tinyPNG = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="

func TestV090HTTPImagesLineageAndAddons(t *testing.T) {
	_, srv, token := startAPI(t, "v090.db")
	dir := writeDomain(t)
	_ = post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
		},
	})
	admitted := post(t, token, srv.URL+"/api/cases", map[string]any{
		"domain_id": "catalog-cleanup", "item_id": "cluster-img", "auto_advance": false,
		"images": []map[string]any{{"url": tinyPNG, "alt": "sku photo", "caption": "front label"}},
	})
	caseID := admitted["id"].(string)
	images, _ := admitted["images"].([]any)
	if len(images) != 1 {
		t.Fatalf("admit images %#v", admitted["images"])
	}
	code, refused := postStatus(t, token, srv.URL+"/api/cases", map[string]any{
		"domain_id": "catalog-cleanup", "item_id": "cluster-bad", "auto_advance": false,
		"images": []map[string]any{{"url": "javascript:alert(1)"}},
	})
	if code < 300 {
		t.Fatalf("unsafe image should refuse: %d %#v", code, refused)
	}
	lineage, _ := get(t, token, srv.URL+"/api/v1/cases/"+caseID+"/lineage").(map[string]any)
	if lineage["case_id"] != caseID {
		t.Fatalf("lineage %#v", lineage)
	}
	installed := post(t, token, srv.URL+"/api/addons", map[string]any{
		"package": map[string]any{
			"name": "price-checks", "version": "1.0.0", "description": "shared",
			"checks": []map[string]any{{
				"id": "sale-price-positive", "assert": map[string]any{"field": "sale_price", "op": "gt", "value": 0},
				"action": "block", "message": "sale_price must be positive",
			}},
		},
	})
	if installed["name"] != "price-checks" {
		t.Fatalf("install %#v", installed)
	}
	listed, _ := get(t, token, srv.URL+"/api/v1/addons").([]any)
	if len(listed) != 1 {
		t.Fatalf("addons %#v", listed)
	}
}
