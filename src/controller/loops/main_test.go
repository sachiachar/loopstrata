package loops_test

import (
	"testing"

	"loopstrata.org/controller/testcluster"
)

// cluster is for all tests of this package. There's one Platform, `default`, and each controller runs its loops for every resource. So a test
// deletes what it made, and no two run at the same time.
var cluster *testcluster.Cluster

func TestMain(m *testing.M) {
	testcluster.Requests = 500
	testcluster.Main(m, &cluster)
}
