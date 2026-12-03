package topology

import (
	"context"
	"fmt"
	"testing"

	"github.com/vynazevedo/lazykube/internal/data"
)

func cluster(appPods, clusterPods, nodes int) Input {
	in := large(appPods - 4)
	for i := range clusterPods - appPods {
		name := fmt.Sprintf("outro-%05d", i)
		row := podRow(name, "uid-"+name, data.TriTrue)
		row.Ref.Namespace = fmt.Sprintf("ns-%d", i%50)
		row.Network.Pod.Labels = data.Labels{{Key: "app", Value: fmt.Sprintf("app-%d", i%200)}}
		in.Network.Pods.Rows = append(in.Network.Pods.Rows, row)
	}
	for i := range nodes {
		in.Network.Nodes.Rows = append(in.Network.Nodes.Rows, nodeRow(fmt.Sprintf("worker-%04d", i), fmt.Sprintf("w-%04d", i), data.TriTrue))
	}
	for i := range 300 {
		name := fmt.Sprintf("svc-%03d", i)
		row := serviceRow(name, "uid-"+name, data.Labels{{Key: "app", Value: fmt.Sprintf("app-%d", i)}})
		row.Ref.Namespace = fmt.Sprintf("ns-%d", i%50)
		in.Network.Services.Rows = append(in.Network.Services.Rows, row)
	}
	return in
}

func TestClusterFixtureShape(t *testing.T) {
	in := cluster(500, 10000, 1000)
	if len(in.App.Pods) != 500 || len(in.Network.Pods.Rows) != 10000 || len(in.Network.Nodes.Rows) < 1000 {
		t.Fatalf("%d pods da aplicação, %d no cluster, %d nodes", len(in.App.Pods), len(in.Network.Pods.Rows), len(in.Network.Nodes.Rows))
	}
	g := build(t, in)
	if len(g.Nodes) > MaxNodes || len(g.Edges) > MaxEdges || !g.Truncated {
		t.Fatalf("%d nós %d arestas", len(g.Nodes), len(g.Edges))
	}
}

func BenchmarkBuild(b *testing.B) {
	for _, c := range []struct {
		name               string
		app, pods, nodeCnt int
	}{{"app500/cluster10k", 500, 10000, 1000}, {"app50/cluster10k", 50, 10000, 1000}, {"app500/so-app", 500, 500, 3}} {
		in := cluster(c.app, c.pods, c.nodeCnt)
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := Build(context.Background(), in, now); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkBuildDense(b *testing.B) {
	for _, c := range []struct {
		name     string
		services int
	}{{"pods196/services202", 200}, {"pods196/services3002", 3000}} {
		in := dense(c.services)
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := Build(context.Background(), in, now); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
