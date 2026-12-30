package netwatch

import (
	"slices"
	"testing"
)

func TestHostDNS(t *testing.T) {
	c, err := Config{Host: HostDNS{Servers: []string{"192.0.2.1:53"}, Search: []string{"Corp.example.", "corp.example"}, Domains: []DomainDNS{
		{"corp.example.", []string{"10.0.0.1:53"}}, {"lab.corp.example", []string{"10.0.0.2:5353"}}, {"two.example", []string{"10.0.0.3:53"}}, {"two.example", []string{"10.0.0.4:53"}}}}}.Normalize()
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"example.org": "192.0.2.1:53", "corp.example": "10.0.0.1:53", "A.Corp.Example.": "10.0.0.1:53",
		"notcorp.example": "192.0.2.1:53", "x.lab.corp.example": "10.0.0.2:5353",
	} {
		if got := c.Host.For(name); !slices.Equal(got, []string{want}) {
			t.Errorf("%s: %v, want %s", name, got, want)
		}
	}
	if got := c.Host.For("x.two.example"); !slices.Equal(got, []string{"10.0.0.3:53", "10.0.0.4:53"}) {
		t.Error("two entries for one domain:", got)
	}
	if !slices.Equal(c.Host.Search, []string{"corp.example"}) {
		t.Error(c.Host.Search)
	}
	if _, err := (Config{Host: HostDNS{Servers: []string{"dns.example:53"}}}).Normalize(); err == nil {
		t.Error("a name is no address")
	}
}
