package main

import (
	"deadcodeguardfixture/internal/consumer"
	"deadcodeguardfixture/internal/phantom"
)

func main() {
	var c phantom.Cross
	consumer.Configure(&c)
	println(consumer.ReadTestOnly(c))
}
