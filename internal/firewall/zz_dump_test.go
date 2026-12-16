package firewall

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
)

func TestZZShow(t *testing.T) {
	f := os.Getenv("FW_SHOW")
	if f == "" {
		t.Skip()
	}
	b, _ := os.ReadFile("testdata/" + f + ".out")
	s, err := Parse(string(b), "10.0.0.5 50000 10.0.0.9 22")
	if err != nil {
		t.Fatal(err)
	}
	s.Raw = nil
	j, _ := json.MarshalIndent(s, "", " ")
	fmt.Println(string(j))
	fmt.Printf("nftChain=%s %s %s pol=%s iptNft=%v ipt6=%v persist=%+v init=%s fwdSvc=%d\n", s.nftChain.Family, s.nftChain.Table, s.nftChain.Name, s.nftChain.Policy, s.iptNft, s.ipt6, s.persist, s.init, len(s.fwdSvc))
}
