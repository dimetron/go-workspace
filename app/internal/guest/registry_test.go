package guest

import (
	"testing"
)

func TestImageTag(t *testing.T) {
	for image, ok := range map[string]bool{
		"app:1.0": true, "team/a-service_x:Dev-1": true, "app": false, "-f:1": false, "app:": false, "app:1 2": false,
		"app:1;x": false, "app:1\n": false, "$(x):1": false,
	} {
		if imageTag.MatchString(image) != ok {
			t.Errorf("%q", image)
		}
	}
}
