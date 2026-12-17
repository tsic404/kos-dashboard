package backend

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/tsic404/kos-dashboard/pkg/dock"
)

const maxInventoryRequestBytes = 1 << 20

// handleInventory serves the KOSD-C-128 private inventory query on the same
// mTLS service as the reconcile trigger. The transport has already verified
// the trusted entry's client identity against the installation's kernel CA.
// The handler validates the request shape, serializes with reconcile rounds
// and returns one JSON answer; HTTP 200 does not itself mean the gate passed.
func (s *Server) handleInventory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeFailure(w, http.StatusMethodNotAllowed, CodeInventoryMethod, "盘点查询只接受 POST")
		return
	}
	if s.stopping.Load() {
		writeFailure(w, http.StatusServiceUnavailable, CodeInventoryUnavailable, "后端正在停止")
		return
	}
	request, err := decodeInventoryRequest(r.Header, r.Body)
	if err != nil {
		writeFailure(w, http.StatusBadRequest, CodeInventoryInvalid, err.Error())
		return
	}
	if s.inventory == nil {
		writeFailure(w, http.StatusServiceUnavailable, CodeInventoryUnavailable, "盘点查询不可用")
		return
	}
	s.rounds.Lock()
	defer s.rounds.Unlock()
	if s.stopping.Load() {
		writeFailure(w, http.StatusServiceUnavailable, CodeInventoryUnavailable, "后端正在停止")
		return
	}
	response := s.inventory.Inventory(r.Context(), request)
	if response.Objects == nil {
		response.Objects = []dock.InventoryObject{}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(response)
}

// decodeInventoryRequest validates one KOSD-C-128 query body: every listed key
// must be present with the frozen type, null is allowed only for
// previousOpenedEpoch, and the fence must be closed_drained for a positive
// decimal epoch. Unknown fields are ignored for KOSD-C-12 forward compatibility.
func decodeInventoryRequest(header http.Header, body io.Reader) (dock.InventoryRequest, error) {
	mediaType, _, err := mime.ParseMediaType(header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return dock.InventoryRequest{}, fmt.Errorf("盘点查询请求必须使用 application/json")
	}
	data, err := io.ReadAll(io.LimitReader(body, maxInventoryRequestBytes+1))
	if err != nil {
		return dock.InventoryRequest{}, fmt.Errorf("盘点查询请求体无法读取")
	}
	if len(data) > maxInventoryRequestBytes {
		return dock.InventoryRequest{}, fmt.Errorf("盘点查询请求体过大")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	var top map[string]json.RawMessage
	if err := decoder.Decode(&top); err != nil || top == nil {
		return dock.InventoryRequest{}, fmt.Errorf("盘点查询请求体不是 JSON 对象")
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return dock.InventoryRequest{}, fmt.Errorf("盘点查询请求带有多余内容")
	}

	requestID, err := inventoryString(top, "requestId")
	if err != nil {
		return dock.InventoryRequest{}, err
	}
	installationUID, err := inventoryString(top, "installationUID")
	if err != nil {
		return dock.InventoryRequest{}, err
	}
	namespace, err := inventoryString(top, "namespace")
	if err != nil {
		return dock.InventoryRequest{}, err
	}
	rawFence, present := top["writeFence"]
	if !present {
		return dock.InventoryRequest{}, fmt.Errorf("盘点查询缺少 writeFence")
	}
	var fence map[string]json.RawMessage
	if isJSONNull(rawFence) || json.Unmarshal(rawFence, &fence) != nil || fence == nil {
		return dock.InventoryRequest{}, fmt.Errorf("writeFence 必须是对象")
	}
	epoch, err := inventoryEpoch(fence, "epoch", false)
	if err != nil {
		return dock.InventoryRequest{}, err
	}
	state, err := inventoryString(fence, "state")
	if err != nil {
		return dock.InventoryRequest{}, err
	}
	if state != dock.InventoryFenceClosedDrained {
		return dock.InventoryRequest{}, fmt.Errorf("writeFence.state 必须是 %s", dock.InventoryFenceClosedDrained)
	}
	previous, err := inventoryEpoch(fence, "previousOpenedEpoch", true)
	if err != nil {
		return dock.InventoryRequest{}, err
	}
	return dock.InventoryRequest{
		RequestID:       requestID,
		InstallationUID: installationUID,
		Namespace:       namespace,
		WriteFence: dock.InventoryFence{
			Epoch:               *epoch,
			State:               state,
			PreviousOpenedEpoch: previous,
		},
	}, nil
}

// inventoryString reads one required non-empty string field.
func inventoryString(object map[string]json.RawMessage, key string) (string, error) {
	raw, present := object[key]
	if !present {
		return "", fmt.Errorf("盘点查询缺少 %s", key)
	}
	if isJSONNull(raw) {
		return "", fmt.Errorf("盘点查询 %s 不能为 null", key)
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", fmt.Errorf("盘点查询 %s 必须是字符串", key)
	}
	if strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("盘点查询 %s 不能为空", key)
	}
	return value, nil
}

// inventoryEpoch reads one canonical positive decimal epoch string, or null
// when the field is explicitly nullable.
func inventoryEpoch(object map[string]json.RawMessage, key string, nullable bool) (*string, error) {
	raw, present := object[key]
	if !present {
		return nil, fmt.Errorf("盘点查询缺少 %s", key)
	}
	if isJSONNull(raw) {
		if nullable {
			return nil, nil
		}
		return nil, fmt.Errorf("盘点查询 %s 不能为 null", key)
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, fmt.Errorf("盘点查询 %s 必须是字符串", key)
	}
	if !validInventoryEpoch(value) {
		return nil, fmt.Errorf("盘点查询 %s 必须是正整数的十进制字符串", key)
	}
	return &value, nil
}

// validInventoryEpoch reports whether value is a canonical positive integer
// decimal string within int64.
func validInventoryEpoch(value string) bool {
	if value == "" || value[0] < '1' || value[0] > '9' {
		return false
	}
	for index := 1; index < len(value); index++ {
		if value[index] < '0' || value[index] > '9' {
			return false
		}
	}
	_, err := strconv.ParseInt(value, 10, 64)
	return err == nil
}

func isJSONNull(raw json.RawMessage) bool {
	return string(bytes.TrimSpace(raw)) == "null"
}
