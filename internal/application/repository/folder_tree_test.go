package repository

import (
	"context"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"testing"
)

func TestFolderTreeCaseSensitive(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	db.Exec("create table folders(folder_path text)")
	for _, v := range []string{"Docs", "Docs/a", "docs/b", "DocsZ", "文_%/x", "文AB/y"} {
		db.Exec("insert into folders values(?)", v)
	}
	for k, n := range map[string]int64{"Docs": 2, "文_%": 1, "docs": 1} {
		var count int64
		if err := folderTree(db.Table("folders"), k).Count(&count).Error; err != nil || n != count {
			t.Fatal(k, n, count, err)
		}
	}
}

func TestFolderRenameCaseSensitive(t *testing.T) {
	db, e := gorm.Open(sqlite.Open(":memory:?_txlock=immediate"), &gorm.Config{})
	if e != nil {
		t.Fatal(e)
	}
	if e = db.Exec("create table knowledges(id text primary key,knowledge_base_id text,folder_path text,deleted_at datetime,updated_at datetime)").Error; e != nil {
		t.Fatal(e)
	}
	if e = db.Exec("insert into knowledges(id,knowledge_base_id,folder_path) values('1','a','Docs'),('2','a','Docs/S'),('3','a','docs/S'),('4','b','Docs/S')").Error; e != nil {
		t.Fatal(e)
	}
	r := knowledgeRepository{db: db}
	n, e := r.RenameKnowledgeFolderPath(context.Background(), "a", "Docs", "X")
	if e != nil || n != 2 {
		t.Fatal(n, e)
	}
	var got []string
	db.Table("knowledges").Order("id").Pluck("folder_path", &got)
	if len(got) != 4 || got[0] != "X" || got[1] != "X/S" || got[2] != "docs/S" || got[3] != "Docs/S" {
		t.Fatal(got)
	}
}
