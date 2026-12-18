package repo

import (
	"testing"

	"github.com/spock2300/vmake/internal/testgit"
)

func TestMain(m *testing.M) {
	defer testgit.Prepare()()
	m.Run()
}
