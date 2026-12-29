package release

import "testing"

func TestClientSymbolsRepositoryDistinctApps(t *testing.T) {
	seen := map[string]string{}
	for _, app := range []string{"shop.ios", "shop_ios", "shop-ios", "shop-dios", "shop-hios"} {
		repo, err := ClientSymbolsRepository("registry/org/project", app)
		if err != nil {
			t.Fatal(err)
		}
		tag, err := ClientSymbolsTag("412")
		if err != nil {
			t.Fatal(err)
		}
		key := repo + ":" + tag
		if prev := seen[key]; prev != "" {
			t.Fatalf("%s and %s collide at %s", prev, app, key)
		}
		seen[key] = app
	}
}
