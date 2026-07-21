package mariadb_test

import (
	"testing"

	"github.com/riveraja/maricap/internal/mariadb"
)

func TestDetectCapabilitiesAcrossSupportedVersions(t *testing.T) {
	tests := []struct {
		version          string
		variables        map[string]string
		wantBufferMax    bool
		wantChangeBuffer bool
	}{
		{
			version:          "10.6.18-MariaDB-log",
			variables:        map[string]string{"innodb_buffer_pool_size": "1073741824"},
			wantBufferMax:    false,
			wantChangeBuffer: true,
		},
		{
			version:          "10.11.12-MariaDB",
			variables:        map[string]string{"innodb_buffer_pool_size_max": "2147483648"},
			wantBufferMax:    true,
			wantChangeBuffer: true,
		},
		{
			version:          "11.4.6-MariaDB",
			variables:        map[string]string{"innodb_buffer_pool_size_max": "2147483648"},
			wantBufferMax:    true,
			wantChangeBuffer: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.version, func(t *testing.T) {
			got, err := mariadb.DetectCapabilities(tt.version, tt.variables)
			if err != nil {
				t.Fatal(err)
			}
			if got.BufferPoolSizeMax != tt.wantBufferMax {
				t.Fatalf("BufferPoolSizeMax = %v, want %v", got.BufferPoolSizeMax, tt.wantBufferMax)
			}
			if got.ChangeBuffer != tt.wantChangeBuffer {
				t.Fatalf("ChangeBuffer = %v, want %v", got.ChangeBuffer, tt.wantChangeBuffer)
			}
			if got.BufferPoolInstances {
				t.Fatal("innodb_buffer_pool_instances must be unavailable on MariaDB 10.6+")
			}
		})
	}
}

func TestDetectCapabilitiesRejectsUnsupportedVersion(t *testing.T) {
	if _, err := mariadb.DetectCapabilities("10.5.27-MariaDB", nil); err == nil {
		t.Fatal("DetectCapabilities() error = nil, want unsupported version")
	}
}
