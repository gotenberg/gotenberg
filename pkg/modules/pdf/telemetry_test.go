package pdf

import (
	"context"
	"maps"
	"testing"
	"time"

	"github.com/gotenberg/litho/pkg/models"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestObserveSharedMemory(t *testing.T) {
	for _, tc := range []struct {
		name  string
		limit int64
		want  map[string]float64
	}{
		{"bounded", 1 << 30, map[string]float64{
			"gotenberg.shared_memory.usage":     512,
			"gotenberg.shared_memory.limit":     1 << 30,
			"gotenberg.shared_memory.waits":     3,
			"gotenberg.shared_memory.wait.time": 1.5,
			"gotenberg.shared_memory.restarts":  2,
			"gotenberg.shared_memory.refusals":  1,
		}},
		{"unbounded", 0, map[string]float64{
			"gotenberg.shared_memory.usage":     512,
			"gotenberg.shared_memory.waits":     3,
			"gotenberg.shared_memory.wait.time": 1.5,
			"gotenberg.shared_memory.restarts":  2,
			"gotenberg.shared_memory.refusals":  1,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := sdkmetric.NewManualReader()
			previous := otel.GetMeterProvider()
			otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
			t.Cleanup(func() { otel.SetMeterProvider(previous) })

			err := observeSharedMemory(func() models.MemoryPoolStats {
				return models.MemoryPoolStats{Held: 512, Waits: 3, Waited: 1500 * time.Millisecond, Restarts: 2, Refusals: 1}
			}, tc.limit)
			if err != nil {
				t.Fatal(err)
			}

			var collected metricdata.ResourceMetrics
			err = reader.Collect(context.Background(), &collected)
			if err != nil {
				t.Fatal(err)
			}

			got := make(map[string]float64)
			for _, scope := range collected.ScopeMetrics {
				for _, m := range scope.Metrics {
					switch data := m.Data.(type) {
					case metricdata.Sum[int64]:
						got[m.Name] = float64(data.DataPoints[0].Value)
					case metricdata.Sum[float64]:
						got[m.Name] = data.DataPoints[0].Value
					}
				}
			}

			if !maps.Equal(got, tc.want) {
				t.Errorf("metrics = %v, want %v", got, tc.want)
			}
		})
	}
}
