package management

import (
	"encoding/json"
	"net/http"
)

const FeatureRequiresPostgresReason = "FEATURE_REQUIRES_POSTGRES"

type SystemFeatures struct {
	MultiNode           bool `json:"multiNode"`
	Analytics           bool `json:"analytics"`
	RequestHistory      bool `json:"requestHistory"`
	SystemErrors        bool `json:"systemErrors"`
	DatabaseDiagnostics bool `json:"databaseDiagnostics"`
	MigrateToPostgres   bool `json:"migrateToPostgres"`
}

type SystemCapabilities struct {
	StorageDriver string         `json:"storageDriver"`
	Features      SystemFeatures `json:"features"`
}

func DefaultPostgresCapabilities() SystemCapabilities {
	return SystemCapabilities{
		StorageDriver: "postgres",
		Features: SystemFeatures{
			MultiNode:           true,
			Analytics:           true,
			RequestHistory:      true,
			SystemErrors:        true,
			DatabaseDiagnostics: true,
			MigrateToPostgres:   false,
		},
	}
}

func DefaultSQLiteCapabilities() SystemCapabilities {
	return SystemCapabilities{
		StorageDriver: "sqlite",
		Features: SystemFeatures{
			MultiNode:           false,
			Analytics:           false,
			RequestHistory:      false,
			SystemErrors:        false,
			DatabaseDiagnostics: false,
			MigrateToPostgres:   true,
		},
	}
}

// FailFeatureRequiresPostgres writes a 501 envelope while keeping Envelope.Code
// strictly numeric for adminui FetchJson compatibility.
func FailFeatureRequiresPostgres(w http.ResponseWriter) {
	tid := TransactionID()
	msg := "当前存储模式不支持此功能"
	errMsg := FeatureRequiresPostgresReason
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Act-Trace-Id", tid)
	w.WriteHeader(http.StatusNotImplemented)
	data, err := json.Marshal(map[string]string{
		"requestId": tid,
		"reason":    FeatureRequiresPostgresReason,
	})
	if err != nil {
		data = []byte("null")
	}
	_ = json.NewEncoder(w).Encode(Envelope{
		Code:   http.StatusNotImplemented,
		Msg:    &msg,
		ErrMsg: &errMsg,
		TID:    tid,
		Data:   data,
	})
}
