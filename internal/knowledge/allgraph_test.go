package knowledge

import (
	"context"
	"path/filepath"
	"testing"
)

func TestAllGraphWithALimitKeepsTheBestConnected(t *testing.T) {
	ctx := context.Background()
	s, err := OpenKeywordOnly(filepath.Join(t.TempDir(), "k.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, q := range []string{
		`INSERT INTO graph_nodes (id, vector, content, node_type) VALUES ('hub',x'00','hub','T'),('a',x'00','a','T'),('b',x'00','b','T'),('c',x'00','c','T'),('p',x'00','text','chunk')`,
		`INSERT INTO graph_edges (id, from_node_id, to_node_id, edge_type) VALUES ('1','hub','a','R'),('2','hub','b','R'),('3','a','b','R'),('4','hub','c','R'),('5','p','hub','R'),('6','p','a','R'),('7','p','b','R')`,
	} {
		if _, err := s.db.SQL().ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	gv, err := s.AllGraph(ctx, 3)
	if err != nil || len(gv.Nodes) != 3 || gv.Nodes[0].ID != "hub" || len(gv.Edges) != 3 || gv.Total != 5 {
		t.Errorf("limited: %+v, %v", gv, err)
	}
	if gv, err = s.AllGraph(ctx, 0); err != nil || len(gv.Nodes) != 5 || len(gv.Edges) != 7 || gv.Total != 0 {
		t.Errorf("whole: %+v, %v", gv, err)
	}
}
