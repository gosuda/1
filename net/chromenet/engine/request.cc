// Copyright 2026 Go Suda. MIT License.

#ifdef UNSAFE_BUFFERS_BUILD
#pragma allow_unsafe_buffers
#endif

#include <string.h>

#include <algorithm>
#include <compare>
#include <numeric>
#include <optional>
#include <string_view>
#include <utility>

#include "base/check.h"
#include "base/functional/bind.h"
#include "base/location.h"
#include "base/memory/weak_ptr.h"
#include "base/strings/strcat.h"
#include "base/strings/string_number_conversions.h"
#include "base/strings/string_split.h"
#include "base/strings/string_util.h"
#include "base/supports_user_data.h"
#include "net/base/io_buffer.h"
#include "net/base/load_flags.h"
#include "net/base/net_errors.h"
#include "net/base/network_delegate_impl.h"
#include "net/base/network_handle.h"
#include "net/base/request_priority.h"
#include "net/base/upload_data_stream.h"
#include "net/cert/x509_certificate.h"
#include "net/http/http_connection_info.h"
#include "net/http/http_response_headers.h"
#include "net/http/http_response_info.h"
#include "net/http/http_util.h"
#include "net/ssl/ssl_private_key.h"
#include "net/traffic_annotation/network_traffic_annotation.h"
#include "net/url_request/redirect_info.h"
#include "net/url_request/referrer_policy.h"
#include "net/url_request/url_request_context.h"
#include "net/url_request/url_request_job.h"
#include "third_party/chromenet/chrome_net.h"
#include "third_party/chromenet/internal.h"

namespace chromenet {

namespace {

constexpr net::NetworkTrafficAnnotationTag kTrafficAnnotation =
    net::DefineNetworkTrafficAnnotation("chromenet_request", R"(
      semantics {
        sender: "chromenet"
        description: "An HTTP request issued by a Go program through gosuda.org/chromenet."
        trigger: "The Go program sends a request."
        data: "Whatever the Go program sends."
        destination: OTHER
      }
      policy {
        cookies_allowed: NO
        setting: "Not applicable: the engine is a library."
        policy_exception_justification: "Not applicable: the engine is a library."
      })");

constexpr size_t kMaxCustomHeaderOrder = 256;

const void* const kRequestOrderUserDataKey = &kRequestOrderUserDataKey;

struct RequestOrderData : public base::SupportsUserData::Data {
  explicit RequestOrderData(base::flat_map<std::string, size_t> order)
      : custom_order(std::move(order)) {}
  ~RequestOrderData() override = default;

  void InvalidatePending() { weak_factory.InvalidateWeakPtrs(); }
  base::WeakPtr<RequestOrderData> AsWeakPtr() { return weak_factory.GetWeakPtr(); }

  base::flat_map<std::string, size_t> custom_order;
  base::WeakPtrFactory<RequestOrderData> weak_factory{this};
};

RequestOrderData* GetOrderData(net::URLRequest* request) {
  return request ? static_cast<RequestOrderData*>(request->GetUserData(kRequestOrderUserDataKey))
                 : nullptr;
}

// Canonical Chrome desktop request header ordering (single source of truth).
// Transport-managed framing headers (Content-Length, and on HTTP/1.1 Host, Connection,
// Proxy-Connection, Transfer-Encoding) are emitted before extra headers by //net; when Priority
// is omitted by the caller, Chromium's auto-generated priority header is appended last.
size_t ChromeHeaderRank(std::string_view lower) {
  if (lower == "pragma") return 10;
  if (lower == "cache-control") return 20;
  if (lower == "sec-ch-ua") return 30;
  if (lower == "sec-ch-ua-mobile") return 31;
  if (lower == "sec-ch-ua-platform") return 32;
  if (lower == "sec-ch-ua-arch") return 33;
  if (lower == "sec-ch-ua-bitness") return 34;
  if (lower == "sec-ch-ua-full-version") return 35;
  if (lower == "sec-ch-ua-full-version-list") return 36;
  if (lower == "sec-ch-ua-model") return 37;
  if (lower == "sec-ch-ua-platform-version") return 38;
  if (lower == "sec-ch-ua-wow64") return 39;
  if (lower == "sec-ch-ua-form-factors") return 40;
  if (lower.starts_with("sec-ch-")) return 45;
  if (lower == "dnt") return 50;
  if (lower == "upgrade-insecure-requests") return 60;
  if (lower == "user-agent") return 70;
  if (lower == "content-type") return 80;
  if (lower == "accept") return 90;
  if (lower == "origin") return 110;
  if (lower == "sec-fetch-site") return 120;
  if (lower == "sec-fetch-mode") return 121;
  if (lower == "sec-fetch-user") return 122;
  if (lower == "sec-fetch-dest") return 123;
  if (lower.starts_with("sec-fetch-")) return 125;
  if (lower == "referer") return 130;
  if (lower == "accept-encoding") return 140;
  if (lower == "accept-language") return 150;
  if (lower == "cookie") return 160;
  if (lower == "priority") return 170;
  return 100;
}

class HeaderOrderNetworkDelegate final : public net::NetworkDelegateImpl {
 public:
  HeaderOrderNetworkDelegate() = default;
  ~HeaderOrderNetworkDelegate() override = default;

 private:
  int OnBeforeStartTransaction(net::URLRequest* request,
                               const net::HttpRequestHeaders& headers,
                               OnBeforeStartTransactionCallback callback) override {
    RequestOrderData* data = GetOrderData(request);
    if (!data) {
      return net::OK;
    }
    const auto& vec = headers.GetHeaderVector();
    if (vec.size() <= 1) {
      return net::OK;
    }
    struct HeaderSortKey {
      int group;
      size_t rank;
      std::string lower;
      auto operator<=>(const HeaderSortKey&) const = default;
    };
    std::vector<HeaderSortKey> keys;
    keys.reserve(vec.size());
    for (const auto& pair : vec) {
      std::string lower = base::ToLowerASCII(pair.key);
      if (auto it = data->custom_order.find(lower); it != data->custom_order.end()) {
        keys.push_back(HeaderSortKey{0, it->second, {}});
      } else {
        size_t rank = ChromeHeaderRank(lower);
        keys.push_back(HeaderSortKey{1, rank, std::move(lower)});
      }
    }
    std::vector<size_t> indices(vec.size());
    std::iota(indices.begin(), indices.end(), 0);
    std::stable_sort(indices.begin(), indices.end(),
                     [&keys](size_t a, size_t b) { return keys[a] < keys[b]; });
    if (std::is_sorted(indices.begin(), indices.end())) {
      return net::OK;
    }
    net::HttpRequestHeaders reordered;
    for (size_t idx : indices) {
      reordered.SetHeader(vec[idx].key, vec[idx].value);
    }
    NetRunner()->PostTask(
        FROM_HERE,
        base::BindOnce(
            [](base::WeakPtr<RequestOrderData> guard, OnBeforeStartTransactionCallback cb,
               net::HttpRequestHeaders updated) {
              if (!guard) {
                return;
              }
              std::move(cb).Run(net::OK, std::optional<net::HttpRequestHeaders>(std::move(updated)));
            },
            data->AsWeakPtr(), std::move(callback), std::move(reordered)));
    return net::ERR_IO_PENDING;
  }

  void OnCompleted(net::URLRequest* request, bool started, int net_error) override {
    if (RequestOrderData* data = GetOrderData(request)) {
      data->InvalidatePending();
    }
  }

  void OnURLRequestDestroyed(net::URLRequest* request) override {
    if (RequestOrderData* data = GetOrderData(request)) {
      data->InvalidatePending();
    }
  }
};

}  // namespace

std::unique_ptr<net::NetworkDelegate> CreateHeaderOrderNetworkDelegate() {
  return std::make_unique<HeaderOrderNetworkDelegate>();
}

// RequestCore -------------------------------------------------------------------------------

RequestCore::RequestCore() : cv_(&lock_) {}
RequestCore::~RequestCore() = default;

void RequestCore::SetHead(std::string head) {
  base::AutoLock hold(lock_);
  if (finished_ || head_ready_) {
    return;
  }
  head_ready_ = true;
  head_ = std::move(head);
  cv_.Broadcast();
}

void RequestCore::Finish(int error) {
  base::AutoLock hold(lock_);
  if (finished_) {
    return;
  }
  finished_ = true;
  error_ = error;
  cv_.Broadcast();
}

void RequestCore::CompleteRead(const char* data, int result) {
  base::AutoLock hold(lock_);
  read_pending_ = false;
  read_result_ = result;
  read_data_.clear();
  if (result > 0) {
    read_data_.assign(data, data + result);
  } else if (!finished_) {
    finished_ = true;
    error_ = result;  // net::OK (0) at the end of the body
  }
  cv_.Broadcast();
}

void RequestCore::CompleteWrite(uint32_t epoch, int result) {
  base::AutoLock hold(lock_);
  if (!write_pending_ || write_epoch_ != epoch) {
    return;
  }
  write_pending_ = false;
  write_result_ = result;
  cv_.Broadcast();
}

void RequestCore::RequestRewind(uint32_t new_epoch) {
  base::AutoLock hold(lock_);
  if (finished_) {
    return;
  }
  current_epoch_ = new_epoch;
  write_pending_ = false;
  cv_.Broadcast();
}

void RequestCore::UploadDestroyed() {
  base::AutoLock hold(lock_);
  upload_closed_ = true;
  if (write_pending_) {
    write_pending_ = false;
    write_result_ = finished_ ? error_ : net::ERR_ABORTED;
  }
  cv_.Broadcast();
}

int RequestCore::WaitHead(std::string* head) {
  base::AutoLock hold(lock_);
  while (!head_ready_ && !finished_) {
    cv_.Wait();
  }
  if (head_ready_) {
    *head = head_;
    return net::OK;
  }
  return error_ != net::OK ? error_ : net::ERR_EMPTY_RESPONSE;
}

void RequestCore::BeginRead() {
  base::AutoLock hold(lock_);
  read_data_.clear();
  read_result_ = 0;
  read_pending_ = !finished_;
}

size_t RequestCore::WaitRead(char* buf, size_t cap, bool* eof, int* net_error) {
  base::AutoLock hold(lock_);
  while (read_pending_ && !finished_) {
    cv_.Wait();
  }
  read_pending_ = false;
  if (read_result_ > 0) {
    size_t n = std::min(cap, read_data_.size());
    memcpy(buf, read_data_.data(), n);
    read_data_.clear();
    read_result_ = 0;
    *eof = false;
    *net_error = net::OK;
    return n;
  }
  *eof = true;
  *net_error = read_result_ < 0 ? read_result_ : error_;
  return 0;
}

int RequestCore::BeginWrite(uint32_t epoch) {
  base::AutoLock hold(lock_);
  if (finished_) {
    return error_ != net::OK ? error_ : net::ERR_ABORTED;
  }
  if (epoch < current_epoch_) {
    return CHROME_NET_REWIND;
  }
  if (epoch > current_epoch_) {
    return net::ERR_INVALID_ARGUMENT;
  }
  if (upload_closed_) {
    return net::ERR_ABORTED;
  }
  write_epoch_ = epoch;
  write_result_ = net::OK;
  write_pending_ = true;
  return net::OK;
}

int RequestCore::WaitWrite(uint32_t epoch, bool wait_for_head) {
  base::AutoLock hold(lock_);
  for (;;) {
    if (finished_) {
      write_pending_ = false;
      return error_;
    }
    if (current_epoch_ > epoch) {
      write_pending_ = false;
      return CHROME_NET_REWIND;
    }
    if (!write_pending_) {
      if (write_result_ != net::OK) {
        return write_result_;
      }
      if (!wait_for_head || head_ready_ || upload_closed_) {
        return net::OK;
      }
    } else if (upload_closed_) {
      write_pending_ = false;
      return net::ERR_ABORTED;
    }
    cv_.Wait();
  }
}

// ParseRequestHead --------------------------------------------------------------------------

bool ParseRequestHead(const char* data, size_t len, uint32_t flags, RequestParams* out) {
  if (data == nullptr || len == 0) {
    return false;
  }
  std::string_view view(data, len);
  if (view.back() == '\n') {
    view.remove_suffix(1);
  }
  if (view.empty()) {
    return false;
  }
  std::vector<std::string_view> lines =
      base::SplitStringPiece(view, "\n", base::KEEP_WHITESPACE, base::SPLIT_WANT_ALL);
  if (lines.empty()) {
    return false;
  }
  auto strip_cr = [](std::string_view s) {
    if (!s.empty() && s.back() == '\r') {
      s.remove_suffix(1);
    }
    return s;
  };
  std::string_view first = strip_cr(lines[0]);
  if (first.empty()) {
    return false;
  }
  size_t sp = first.find(' ');
  if (sp == std::string_view::npos) {
    return false;
  }
  std::string_view method = first.substr(0, sp);
  if (!net::HttpUtil::IsToken(method)) {
    return false;
  }
  GURL url(first.substr(sp + 1));
  if (!url.is_valid() || !url.SchemeIsHTTPOrHTTPS()) {
    return false;
  }
  out->method = std::string(method);
  out->url = std::move(url);
  size_t start_line = 1;
  if ((flags & CHROME_REQ_HEADER_ORDER) != 0) {
    if (lines.size() < 2) {
      return false;
    }
    std::string_view order_line = strip_cr(lines[1]);
    if (order_line.empty()) {
      return false;
    }
    std::vector<std::string_view> tokens =
        base::SplitStringPiece(order_line, ",", base::KEEP_WHITESPACE, base::SPLIT_WANT_ALL);
    if (tokens.empty() || tokens.size() > kMaxCustomHeaderOrder) {
      return false;
    }
    size_t next_rank = 0;
    for (std::string_view tok : tokens) {
      if (tok.empty() || !net::HttpUtil::IsValidHeaderName(tok)) {
        return false;
      }
      if (out->custom_order.try_emplace(base::ToLowerASCII(tok), next_rank).second) {
        ++next_rank;
      }
    }
    start_line = 2;
  }
  for (size_t i = start_line; i < lines.size(); ++i) {
    std::string_view line = strip_cr(lines[i]);
    if (line.empty()) {
      return false;
    }
    size_t colon = line.find(':');
    if (colon == std::string_view::npos) {
      return false;
    }
    std::string_view name = line.substr(0, colon);
    std::string_view value = net::HttpUtil::TrimLWS(line.substr(colon + 1));
    if (!net::HttpUtil::IsValidHeaderName(name) || !net::HttpUtil::IsValidHeaderValue(value)) {
      return false;
    }
    out->headers.SetHeader(name, value);
  }
  if (auto ref = out->headers.GetHeader(net::HttpRequestHeaders::kReferer)) {
    out->referer = std::move(*ref);
    out->headers.RemoveHeader(net::HttpRequestHeaders::kReferer);
  }
  return true;
}

// MemoryUpload ------------------------------------------------------------------------------

// An in-memory upload body delivered inline with chrome_request_start. Supports unlimited rewinds
// natively without round-tripping to the Go client.
class MemoryUpload : public net::UploadDataStream {
 public:
  explicit MemoryUpload(std::string data)
      : net::UploadDataStream(/*is_chunked=*/false, /*identifier=*/0), data_(std::move(data)) {}
  MemoryUpload(const MemoryUpload&) = delete;
  MemoryUpload& operator=(const MemoryUpload&) = delete;
  ~MemoryUpload() override = default;

 private:
  int InitInternal(const net::NetLogWithSource& net_log) override {
    offset_ = 0;
    SetSize(data_.size());
    return net::OK;
  }

  int ReadInternal(net::IOBuffer* buf, int buf_len) override {
    size_t n = std::min(data_.size() - offset_, static_cast<size_t>(buf_len));
    if (n > 0) {
      memcpy(buf->data(), data_.data() + offset_, n);
      offset_ += n;
    }
    return static_cast<int>(n);
  }

  void ResetInternal() override { offset_ = 0; }

  const std::string data_;
  size_t offset_ = 0;
};

// PipeUpload --------------------------------------------------------------------------------

// An upload body that a session thread feeds one chunk at a time. A chunk is acknowledged
// (RequestCore::CompleteWrite) once the network stack consumed all of it, so a writer never has
// more than one chunk in flight. When `can_rewind` is true, InitInternal() after a retry asks
// the Go client to replay the body from byte 0 at epoch+1.
class PipeUpload : public net::UploadDataStream {
 public:
  PipeUpload(int64_t body_len, bool can_rewind, scoped_refptr<RequestCore> core)
      : net::UploadDataStream(/*is_chunked=*/body_len < 0, /*identifier=*/0),
        size_(body_len < 0 ? 0 : static_cast<uint64_t>(body_len)),
        can_rewind_(can_rewind),
        core_(std::move(core)) {}
  PipeUpload(const PipeUpload&) = delete;
  PipeUpload& operator=(const PipeUpload&) = delete;
  ~PipeUpload() override { core_->UploadDestroyed(); }

  void Append(uint32_t epoch, std::string data, bool eof) {
    if (epoch != epoch_) {
      // Stale chunk from an older epoch; RequestCore already woke the caller with CHROME_NET_REWIND.
      return;
    }
    if (waiting_for_rewind_) {
      if (data.empty() && !eof) {
        core_->CompleteWrite(epoch_, net::OK);
        return;
      }
      waiting_for_rewind_ = false;
      offset_ = 0;
      final_ = false;
      if (data.empty()) {
        chunk_.clear();
        outstanding_ = false;
        eof_ = true;
        pending_empty_eof_ = true;
      } else {
        chunk_ = std::move(data);
        outstanding_ = true;
        eof_ = eof;
        pending_empty_eof_ = false;
      }
      if (!is_chunked()) {
        SetSize(size_);
      }
      OnInitCompleted(net::OK);
      return;
    }
    chunk_ = std::move(data);
    offset_ = 0;
    if (chunk_.empty()) {
      if (eof) {
        if (pending_buf_) {
          MarkFinal();
          pending_buf_ = nullptr;
          pending_len_ = 0;
          core_->CompleteWrite(epoch_, net::OK);
          OnReadCompleted(0);
          return;
        }
        // IsEOF before a read makes the HTTP/2 sender skip the empty terminal DATA frame.
        // Defer finality until ReadInternal can complete that read with zero bytes.
        pending_empty_eof_ = true;
        return;
      }
      core_->CompleteWrite(epoch_, net::OK);
      return;
    }
    eof_ = eof;
    outstanding_ = true;
    if (pending_buf_) {
      int n = Fill(pending_buf_.get(), pending_len_);
      pending_buf_ = nullptr;
      pending_len_ = 0;
      OnReadCompleted(n);
    }
  }

 private:
  static constexpr int kMaxRewinds = 5;

  int InitInternal(const net::NetLogWithSource& net_log) override {
    if (started_) {
      if (!can_rewind_ || rewind_count_ >= kMaxRewinds) {
        return net::ERR_UPLOAD_STREAM_REWIND_NOT_SUPPORTED;
      }
      rewind_count_++;
      epoch_++;
      chunk_.clear();
      offset_ = 0;
      outstanding_ = false;
      eof_ = false;
      final_ = false;
      pending_empty_eof_ = false;
      pending_buf_ = nullptr;
      pending_len_ = 0;
      waiting_for_rewind_ = true;
      core_->RequestRewind(epoch_);
      return net::ERR_IO_PENDING;
    }
    if (!is_chunked()) {
      SetSize(size_);
    }
    return net::OK;
  }

  int ReadInternal(net::IOBuffer* buf, int buf_len) override {
    started_ = true;
    if (outstanding_) {
      return Fill(buf, buf_len);
    }
    if (pending_empty_eof_) {
      pending_empty_eof_ = false;
      MarkFinal();
      core_->CompleteWrite(epoch_, net::OK);
      return 0;
    }
    if (final_) {
      return 0;
    }
    pending_buf_ = buf;
    pending_len_ = buf_len;
    return net::ERR_IO_PENDING;
  }

  void ResetInternal() override {
    pending_buf_ = nullptr;
    pending_len_ = 0;
    waiting_for_rewind_ = false;
  }

  int Fill(net::IOBuffer* buf, int buf_len) {
    size_t n = std::min(chunk_.size() - offset_, static_cast<size_t>(buf_len));
    memcpy(buf->data(), chunk_.data() + offset_, n);
    offset_ += n;
    if (offset_ == chunk_.size()) {
      outstanding_ = false;
      chunk_.clear();
      offset_ = 0;
      if (eof_) {
        MarkFinal();
      }
      core_->CompleteWrite(epoch_, net::OK);
    }
    return static_cast<int>(n);
  }

  void MarkFinal() {
    if (final_) {
      return;
    }
    final_ = true;
    if (is_chunked()) {
      SetIsFinalChunk();
    }
  }

  const uint64_t size_;
  const bool can_rewind_;
  const scoped_refptr<RequestCore> core_;
  uint32_t epoch_ = 0;
  int rewind_count_ = 0;
  bool waiting_for_rewind_ = false;
  bool pending_empty_eof_ = false;
  std::string chunk_;
  size_t offset_ = 0;
  bool outstanding_ = false;
  bool eof_ = false;
  bool final_ = false;
  bool started_ = false;
  scoped_refptr<net::IOBuffer> pending_buf_;
  int pending_len_ = 0;
};

// Job ---------------------------------------------------------------------------------------

Job::Job(scoped_refptr<SharedContext> shared, scoped_refptr<RequestCore> core, bool can_rewind)
    : base::RefCountedDeleteOnSequence<Job>(NetRunner()),
      shared_(std::move(shared)),
      core_(std::move(core)),
      can_rewind_(can_rewind) {}

Job::~Job() {
  upload_ = nullptr;
  request_.reset();
  core_->Finish(net::ERR_ABORTED);
}

void Job::Start(RequestParams params) {
  if (done_) {
    return;
  }
  net::URLRequestContext* context = shared_->context();
  if (!context) {
    Fail(net::ERR_FAILED);
    return;
  }
  request_ = context->CreateRequest(params.url, params.priority, this, kTrafficAnnotation,
                                    net::handles::kInvalidNetworkHandle);
  request_->set_method(params.method);
  request_->set_referrer_policy(net::ReferrerPolicy::NEVER_CLEAR);
  if (!params.referer.empty()) {
    GURL ref_url(params.referer);
    if (ref_url.is_valid()) {
      GURL effective = net::URLRequestJob::ComputeReferrerForPolicy(
          net::ReferrerPolicy::NEVER_CLEAR, ref_url, params.url, nullptr);
      if (effective.is_valid()) {
        request_->SetReferrer(effective.spec());
      }
    }
  }
  request_->SetExtraRequestHeaders(params.headers);
  request_->SetUserData(kRequestOrderUserDataKey,
                        std::make_unique<RequestOrderData>(std::move(params.custom_order)));
  request_->SetLoadFlags(net::LOAD_DISABLE_CACHE | net::LOAD_DO_NOT_SAVE_COOKIES);
  if (params.body_complete) {
    if (!params.initial_body.empty()) {
      request_->set_upload(std::make_unique<MemoryUpload>(std::move(params.initial_body)));
    }
  } else if (params.body_len != 0) {
    auto upload = std::make_unique<PipeUpload>(params.body_len, params.can_rewind, core_);
    upload_ = upload.get();
    request_->set_upload(std::move(upload));
  }
  request_->Start();
}

void Job::Read(size_t cap) {
  if (done_ || !request_) {
    core_->CompleteRead(nullptr, 0);
    return;
  }
  if (redirected_) {
    // The redirect stays deferred; the Go client follows it with a new request.
    done_ = true;
    core_->CompleteRead(nullptr, 0);
    return;
  }
  read_buf_ = base::MakeRefCounted<net::IOBufferWithSize>(cap);
  int rv = request_->Read(read_buf_.get(), static_cast<int>(cap));
  if (rv != net::ERR_IO_PENDING) {
    ReadCompleted(rv);
  }
}

void Job::Write(uint32_t epoch, std::string data, bool eof) {
  if (done_ || !upload_) {
    core_->CompleteWrite(epoch, upload_ ? net::OK : net::ERR_UNEXPECTED);
    return;
  }
  upload_->Append(epoch, std::move(data), eof);
}

void Job::Cancel() {
  if (!done_) {
    done_ = true;
    if (request_) {
      request_->Cancel();
    }
  }
  core_->Finish(net::ERR_ABORTED);
}

void Job::OnReceivedRedirect(net::URLRequest* request,
                             const net::RedirectInfo& redirect_info,
                             bool* defer_redirect) {
  *defer_redirect = true;
  redirected_ = true;
  core_->SetHead(BuildHead(/*redirect=*/true));
}

void Job::OnAuthRequired(net::URLRequest* request, const net::AuthChallengeInfo& auth_info) {
  // The Go caller owns credentials: deliver the 401/407 response instead of prompting.
  request->CancelAuth();
}

void Job::OnCertificateRequested(net::URLRequest* request,
                                 net::SSLCertRequestInfo* cert_request_info) {
  request->ContinueWithCertificate(nullptr, nullptr);
}

void Job::OnSSLCertificateError(net::URLRequest* request,
                                int net_error,
                                const net::SSLInfo& ssl_info,
                                bool fatal) {
  request->CancelWithSSLError(net_error, ssl_info);
}

void Job::OnResponseStarted(net::URLRequest* request, int net_error) {
  if (net_error != net::OK) {
    Fail(net_error);
    return;
  }
  core_->SetHead(BuildHead(/*redirect=*/false));
}

void Job::OnReadCompleted(net::URLRequest* request, int bytes_read) {
  ReadCompleted(bytes_read);
}

void Job::ReadCompleted(int result) {
  core_->CompleteRead(read_buf_ ? read_buf_->data() : nullptr, result);
  read_buf_ = nullptr;
  if (result <= 0) {
    done_ = true;
  }
}

void Job::Fail(int error) {
  done_ = true;
  core_->Finish(error);
}

std::string Job::BuildHead(bool redirect) const {
  const net::HttpResponseHeaders* headers = request_->response_headers();
  const net::HttpResponseInfo& info = request_->response_info();
  std::string proto = info.alpn_negotiated_protocol;
  if (proto.empty() || proto == "unknown") {
    switch (net::HttpConnectionInfoToCoarse(info.connection_info)) {
      case net::HttpConnectionInfoCoarse::kHTTP2:
        proto = "h2";
        break;
      case net::HttpConnectionInfoCoarse::kQUIC:
        proto = "h3";
        break;
      default:
        proto = "http/1.1";
        break;
    }
  }
  std::string head = base::StrCat(
      {base::NumberToString(headers ? headers->response_code() : 0), " ", proto, " ",
       redirect ? "1" : "0", "\n", headers ? headers->GetStatusText() : std::string(), "\n"});
  if (headers) {
    size_t iter = 0;
    std::string name;
    std::string value;
    while (headers->EnumerateHeaderLines(&iter, &name, &value)) {
      base::StrAppend(&head, {name, ": ", value, "\n"});
    }
  }
  return head;
}

}  // namespace chromenet
