package plugin

import (
	"testing"

	"github.com/spock2300/vmake/internal/testgit"
)

func TestMain(m *testing.M) {
	testgit.Prepare()
	m.Run()
}
