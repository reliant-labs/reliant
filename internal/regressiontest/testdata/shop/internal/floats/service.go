package floats

import (
	"fmt"
	"math"
)

type Float32 float32
type Float64 float64

type Deps struct{}

type Service interface {
	Check(x float32, y Float32, z Float64) error
}

type service struct{}

func New(Deps) (Service, error) { return &service{}, nil }

func (*service) Check(x float32, y Float32, z Float64) error {
	for _, v := range []float64{float64(x), float64(y), float64(z)} {
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			return fmt.Errorf("expected a non-finite value, got %v", v)
		}
	}
	return nil
}
