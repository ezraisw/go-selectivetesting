package suite

import (
	"reflect"
	"testing"

	"example.com/demo/chain"
)

type leafSuite struct{}

func newLeafSuite() leafSuite { return leafSuite{} }

func (leafSuite) SetupTest() { chain.Other() }

func (leafSuite) TestViaSuite() { chain.Leaf() }

// Runs the suite through reflection, like testify's suite.Run.
func TestRunner(t *testing.T) {
	s := reflect.ValueOf(newLeafSuite())
	s.MethodByName("SetupTest").Call(nil)
	s.MethodByName("TestViaSuite").Call(nil)
}

func TestUnrelated(t *testing.T) {}
