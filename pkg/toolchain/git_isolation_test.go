package toolchain_test

import (
	"testing"

	"github.com/spock2300/vmake/internal/testgit"
)

func TestMain(m *testing.M) {
	testgit.Prepare()
	m.Run()
}
