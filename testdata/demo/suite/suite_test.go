package suite

import (
	"reflect"
	"testing"

	"example.com/demo/chain"
)

type leafSuite struct{}

func (leafSuite) TestViaSuite() { chain.Leaf() }

// Runs the suite through reflection, like testify's suite.Run.
func TestRunner(t *testing.T) {
	reflect.ValueOf(leafSuite{}).MethodByName("TestViaSuite").Call(nil)
}
