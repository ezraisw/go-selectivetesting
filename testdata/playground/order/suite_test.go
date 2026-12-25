package order

import (
	"reflect"
	"strings"
	"testing"

	"example.com/shop/money"
	"example.com/shop/store"
)

type placeSuite struct {
	t       *testing.T
	orders  *store.Memory
	service *Service
}

func (s *placeSuite) SetupTest() {
	s.orders = store.NewMemory()
	s.service = New(s.orders)
}

func (s *placeSuite) TestPlace() {
	if err := s.service.Place("a", money.New(100), "none"); err != nil {
		s.t.Fatal(err)
	}
	if got, ok := s.orders.Find("a"); !ok || got.Total != money.New(100) {
		s.t.Errorf("Find(a) = %v, %v, want 100 cents", got, ok)
	}
}

// Runs the suite through reflection, like testify's suite.Run.
func TestServiceSuite(t *testing.T) {
	suite := reflect.ValueOf(&placeSuite{t: t})
	for i := 0; i < suite.NumMethod(); i++ {
		if strings.HasPrefix(suite.Type().Method(i).Name, "Test") {
			suite.MethodByName("SetupTest").Call(nil)
			suite.Method(i).Call(nil)
		}
	}
}
