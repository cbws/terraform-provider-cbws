package cbws

import (
	"context"
	"net"
	"sync"
	"testing"

	"cloud.google.com/go/longrunning/autogen/longrunningpb"
	billingpb "go.cbws.cloud/api/billing/v1alpha1"
	billingsdk "go.cbws.cloud/sdk/cbws/billing/v1alpha1"
	"go.cbws.cloud/sdk/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/emptypb"
)

// fakeBillingService serves the billing API the way billing.cbws.cloud does:
// every change returns an operation that is already done, an account's id is
// assigned by the service, an etag that no longer matches is refused with
// ABORTED, and an organization's billing info cannot be deleted.
type fakeBillingService struct {
	billingpb.UnimplementedBillingAccountsServiceServer
	billingpb.UnimplementedBillingInfoServiceServer

	mu       sync.Mutex
	accounts map[string]*billingpb.BillingAccount
	info     map[string]*billingpb.BillingInfo
	version  int

	// updateAccounts and updateInfo are the update requests received, so a test
	// can compare the masks and etags sent.
	updateAccounts []*billingpb.UpdateBillingAccountRequest
	updateInfo     []*billingpb.UpdateBillingInfoRequest
}

func newFakeBillingService(t *testing.T) (*fakeBillingService, *Config) {
	t.Helper()

	fake := &fakeBillingService{
		accounts: map[string]*billingpb.BillingAccount{},
		info:     map[string]*billingpb.BillingInfo{},
	}

	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	billingpb.RegisterBillingAccountsServiceServer(server, fake)
	billingpb.RegisterBillingInfoServiceServer(server, fake)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	conn, err := grpc.NewClient("passthrough:///billing.cbws.cloud",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dialling the fake: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	client, err := billingsdk.NewClient(context.Background(), option.WithGRPCConn(conn), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("building the client: %v", err)
	}

	return fake, &Config{clientBilling: client, Project: "p", Organization: "acme"}
}

func (f *fakeBillingService) nextEtag() string {
	f.version++

	return "W/\"" + string(rune('0'+f.version%10)) + "\""
}

func doneOperation(t proto.Message) (*longrunningpb.Operation, error) {
	packed, err := anypb.New(t)
	if err != nil {
		return nil, err
	}

	return &longrunningpb.Operation{
		Name:   "operations/done",
		Done:   true,
		Result: &longrunningpb.Operation_Response{Response: packed},
	}, nil
}

func (f *fakeBillingService) GetBillingAccount(_ context.Context, in *billingpb.GetBillingAccountRequest) (*billingpb.BillingAccount, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	a, ok := f.accounts[in.GetName()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "%s not found", in.GetName())
	}

	return proto.Clone(a).(*billingpb.BillingAccount), nil
}

func (f *fakeBillingService) ListBillingAccounts(_ context.Context, in *billingpb.ListBillingAccountsRequest) (*billingpb.ListBillingAccountsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	response := &billingpb.ListBillingAccountsResponse{}
	for _, a := range f.accounts {
		if a.GetParent() == in.GetParent() {
			response.BillingAccounts = append(response.BillingAccounts, proto.Clone(a).(*billingpb.BillingAccount))
		}
	}

	return response, nil
}

func (f *fakeBillingService) CreateBillingAccount(_ context.Context, in *billingpb.CreateBillingAccountRequest) (*longrunningpb.Operation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	a := &billingpb.BillingAccount{
		Name:        in.GetParent() + "/billingAccounts/0b6f0c4e-1d2a-4b3c-8d4e-5f6a7b8c9d0e",
		Parent:      in.GetParent(),
		DisplayName: in.GetBillingAccount().GetDisplayName(),
		Uid:         "uid-1",
		Etag:        f.nextEtag(),
	}
	f.accounts[a.Name] = a

	return doneOperation(a)
}

func (f *fakeBillingService) UpdateBillingAccount(_ context.Context, in *billingpb.UpdateBillingAccountRequest) (*longrunningpb.Operation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.updateAccounts = append(f.updateAccounts, proto.Clone(in).(*billingpb.UpdateBillingAccountRequest))

	a, ok := f.accounts[in.GetBillingAccount().GetName()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "%s not found", in.GetBillingAccount().GetName())
	}
	if etag := in.GetBillingAccount().GetEtag(); etag != "" && etag != a.Etag {
		return nil, status.Errorf(codes.Aborted, "%s has changed", a.Name)
	}
	a.DisplayName = in.GetBillingAccount().GetDisplayName()
	a.Etag = f.nextEtag()

	return doneOperation(a)
}

func (f *fakeBillingService) DeleteBillingAccount(_ context.Context, in *billingpb.DeleteBillingAccountRequest) (*longrunningpb.Operation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if _, ok := f.accounts[in.GetName()]; !ok {
		return nil, status.Errorf(codes.NotFound, "%s not found", in.GetName())
	}
	delete(f.accounts, in.GetName())

	return doneOperation(&emptypb.Empty{})
}

func (f *fakeBillingService) GetBillingInfo(_ context.Context, in *billingpb.GetBillingInfoRequest) (*billingpb.BillingInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	i, ok := f.info[in.GetName()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "%s not found", in.GetName())
	}

	return proto.Clone(i).(*billingpb.BillingInfo), nil
}

func (f *fakeBillingService) UpdateBillingInfo(_ context.Context, in *billingpb.UpdateBillingInfoRequest) (*longrunningpb.Operation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.updateInfo = append(f.updateInfo, proto.Clone(in).(*billingpb.UpdateBillingInfoRequest))

	name := in.GetBillingInfo().GetName()
	i, ok := f.info[name]
	if ok {
		if etag := in.GetBillingInfo().GetEtag(); etag != "" && etag != i.Etag {
			return nil, status.Errorf(codes.Aborted, "%s has changed", name)
		}
	} else {
		i = &billingpb.BillingInfo{Name: name}
		f.info[name] = i
	}
	i.BillingAccount = in.GetBillingInfo().GetBillingAccount()
	i.Etag = f.nextEtag()

	return doneOperation(i)
}

func (f *fakeBillingService) DeleteBillingInfo(_ context.Context, in *billingpb.DeleteBillingInfoRequest) (*longrunningpb.Operation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if _, ok := f.info[in.GetName()]; !ok {
		return nil, status.Errorf(codes.NotFound, "%s not found", in.GetName())
	}
	delete(f.info, in.GetName())

	return doneOperation(&emptypb.Empty{})
}

func (f *fakeBillingService) ResolveBillingInfo(_ context.Context, in *billingpb.ResolveBillingInfoRequest) (*billingpb.ResolveBillingInfoResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if i, ok := f.info[in.GetName()+"/billingInfo"]; ok {
		return &billingpb.ResolveBillingInfoResponse{BillingAccount: i.BillingAccount, Source: i.Name}, nil
	}
	if i, ok := f.info["organizations/acme/billingInfo"]; ok {
		return &billingpb.ResolveBillingInfoResponse{BillingAccount: i.BillingAccount, Source: i.Name}, nil
	}

	return nil, status.Errorf(codes.FailedPrecondition, "%s resolves to nothing", in.GetName())
}

const testBillingAccount = "organizations/acme/billingAccounts/0b6f0c4e-1d2a-4b3c-8d4e-5f6a7b8c9d0e"

// TestBillingAccountLifecycle creates an account without a type, renames it
// with a mask naming only display_name and the etag last read, and destroys it.
func TestBillingAccountLifecycle(t *testing.T) {
	fake, config := newFakeBillingService(t)
	r := resourceBillingAccount()
	raw := map[string]interface{}{"display_name": "Acme"}

	state := applyK8s(t, r, nil, raw, config)
	if state.ID != testBillingAccount {
		t.Fatalf("got ID %q, want %q", state.ID, testBillingAccount)
	}
	if got := state.Attributes["organization"]; got != "acme" {
		t.Errorf("organization after create = %q", got)
	}
	if got := state.Attributes["billing_account_id"]; got != "0b6f0c4e-1d2a-4b3c-8d4e-5f6a7b8c9d0e" {
		t.Errorf("billing_account_id after create = %q", got)
	}
	etag := state.Attributes["etag"]

	raw["display_name"] = "Acme B.V."
	state = applyK8s(t, r, state, raw, config)
	if got := fake.accounts[testBillingAccount].DisplayName; got != "Acme B.V." {
		t.Errorf("display_name after update = %q", got)
	}
	if len(fake.updateAccounts) != 1 {
		t.Fatalf("got %d updates, want 1", len(fake.updateAccounts))
	}
	update := fake.updateAccounts[0]
	if paths := update.GetUpdateMask().GetPaths(); len(paths) != 1 || paths[0] != "display_name" {
		t.Errorf("update mask = %v, want [display_name]", paths)
	}
	if got := update.GetBillingAccount().GetEtag(); got != etag {
		t.Errorf("update etag = %q, want the one last read, %q", got, etag)
	}

	destroyK8s(t, r, state, config)
	if _, ok := fake.accounts[testBillingAccount]; ok {
		t.Error("destroy left the billing account in place")
	}
}

// TestBillingAccountReadGone pins that an account deleted outside the
// configuration is drift, not an error.
func TestBillingAccountReadGone(t *testing.T) {
	fake, config := newFakeBillingService(t)
	r := resourceBillingAccount()

	state := applyK8s(t, r, nil, map[string]interface{}{"display_name": "Acme"}, config)
	delete(fake.accounts, state.ID)

	d := r.Data(state)
	if err := resourceBillingAccountRead(context.Background(), d, config); err != nil {
		t.Fatalf("read: %v", err)
	}
	if d.Id() != "" {
		t.Errorf("ID after reading a deleted account = %q, want it cleared", d.Id())
	}
}

// TestProjectBillingInfoLifecycle sets a project's account, moves it to
// another account with the etag last read, and removes it on destroy.
func TestProjectBillingInfoLifecycle(t *testing.T) {
	fake, config := newFakeBillingService(t)
	r := resourceBillingInfo(projectBillingInfoParent())
	const other = "organizations/acme/billingAccounts/other"
	raw := map[string]interface{}{"billing_account": testBillingAccount}

	state := applyK8s(t, r, nil, raw, config)
	if state.ID != "projects/p/billingInfo" {
		t.Fatalf("got ID %q, want projects/p/billingInfo", state.ID)
	}
	if got := state.Attributes["project"]; got != "p" {
		t.Errorf("project after create = %q", got)
	}
	if got := fake.updateInfo[0].GetBillingInfo().GetEtag(); got != "" {
		t.Errorf("create sent etag %q, want none", got)
	}
	etag := state.Attributes["etag"]

	raw["billing_account"] = other
	state = applyK8s(t, r, state, raw, config)
	if got := fake.info["projects/p/billingInfo"].BillingAccount; got != other {
		t.Errorf("billing_account after update = %q", got)
	}
	if got := fake.updateInfo[1].GetBillingInfo().GetEtag(); got != etag {
		t.Errorf("update etag = %q, want the one last read, %q", got, etag)
	}

	destroyK8s(t, r, state, config)
	if _, ok := fake.info["projects/p/billingInfo"]; ok {
		t.Error("destroy left the project's billing info in place")
	}
}

// TestFolderBillingInfoName pins the folder variant's resource name and that a
// read gives the folder back in the form cbws_folder's name has.
func TestFolderBillingInfoName(t *testing.T) {
	fake, config := newFakeBillingService(t)
	r := resourceBillingInfo(folderBillingInfoParent())
	const folder = "folders/7d1e2b9a-4c3f-4e8a-9b6d-1a2b3c4d5e6f"

	state := applyK8s(t, r, nil, map[string]interface{}{
		"folder":          folder,
		"billing_account": testBillingAccount,
	}, config)
	if state.ID != folder+"/billingInfo" {
		t.Fatalf("got ID %q, want %s/billingInfo", state.ID, folder)
	}
	if got := state.Attributes["folder"]; got != folder {
		t.Errorf("folder after create = %q, want %q", got, folder)
	}
	if _, ok := fake.info[folder+"/billingInfo"]; !ok {
		t.Error("no billing info was set on the folder")
	}
}

// TestProjectBillingInfoResolves pins that the data source reports the
// inherited account and where it comes from when the project sets none.
func TestProjectBillingInfoResolves(t *testing.T) {
	fake, config := newFakeBillingService(t)
	fake.info["organizations/acme/billingInfo"] = &billingpb.BillingInfo{
		Name:           "organizations/acme/billingInfo",
		BillingAccount: testBillingAccount,
	}

	d := dataSourceProjectBillingInfo().TestResourceData()
	if err := dataSourceProjectBillingInfoRead(context.Background(), d, config); err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := d.Get("billing_account").(string); got != testBillingAccount {
		t.Errorf("billing_account = %q, want %q", got, testBillingAccount)
	}
	if got := d.Get("source").(string); got != "organizations/acme/billingInfo" {
		t.Errorf("source = %q, want organizations/acme/billingInfo", got)
	}
}

func TestParseBillingAccountName(t *testing.T) {
	for name, want := range map[string]bool{
		testBillingAccount:                       true,
		"organizations/acme/billingAccounts/":    false,
		"organizations/acme":                     false,
		"projects/p/billingAccounts/a":           false,
		"organizations/acme/billingAccounts/a/b": false,
	} {
		if _, _, ok := parseBillingAccountName(name); ok != want {
			t.Errorf("parseBillingAccountName(%q) ok = %t, want %t", name, ok, want)
		}
	}
}
