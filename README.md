# Import Localize

Ứng dụng Windows chuyển bản dịch trực tiếp giữa **Google Sheets** và các file `locale_<mã>.asset` (I2 Localization) của Unity. Giao diện dùng **UU DS · Cam**.

| Chiều | Nguồn | Đích |
|---|---|---|
| **Unity → Sheet** | `locale_<mã>.asset` | Tab `upload_<mã>`, tạo mới khi chưa có |
| **Sheet → Unity** | Tab `export_<mã>` | `locale_<mã>.asset` |

Từ bản 3.0, app viết bằng Go và chạy từ một file `Import_Localize.exe`. App không xuất CSV, chỉ đọc file bảng khi duyệt bản sửa, và không nhận diện ngôn ngữ bản dịch.

## Cách dùng

1. Dán link chia sẻ Google Sheets hoặc Drive, rồi kiểm tra tên bảng hiện dưới ô link.
2. Chọn **Thư mục Unity locale**, ví dụ `Assets/AssetBundle/Localization`. App nhớ thư mục cho lần sau. Bấm nút số tệp để xem danh sách, **Quét lại** sau khi đổi tên hoặc di chuyển file.
3. Chọn chiều truyền và bấm **Xem trước**. Mỗi hàng là một cặp **Nguồn** và **Đích**. **Trước → Sau** là số bản ghi ở đích. **Thêm** xanh lá, **Xóa** đỏ, **Sửa** vàng và **Giữ** xám đếm số key theo từng loại thay đổi.
4. Bấm **Ghi lên Sheet** hoặc **Ghi vào Unity**. Trước khi ghi vào Unity, lưu asset và thoát Play Mode. Sau khi ghi, dùng **Assets → Refresh / Ctrl+R** trong Unity nếu chưa thấy dữ liệu mới.

App đối chiếu mã đầy đủ trong tên file, tên tab, tiêu đề cột dịch và `mLanguages.Code` trong asset. Ví dụ `Portuguese (Brazil)` và `Portuguese (Brazil) [pt-BR]` đều là `pt-BR`. Các cách viết `pt_BR` và `pt-br` là cùng mã. `pt`, `pt-BR` và `pt-PT` có đích riêng. Khi nhiều file hoặc nhiều tab có cùng mã, app báo tên cần sửa và không ghi.

**Unity → Sheet** thay toàn bộ nội dung của tab đích. App chỉ ghi các tab hoặc asset có thay đổi, và kiểm tra lại dữ liệu ngay trước khi ghi. Nếu dữ liệu đã đổi từ lúc xem trước, app dừng để bạn xem trước lại.

Bấm vào một ô **Thêm**, **Xóa**, **Sửa** hoặc **Giữ** để xem từng key thuộc loại đó. Kéo vạch giữa hai tiêu đề để chỉnh độ rộng cột; app nhớ độ rộng riêng của từng bảng, nhấp đúp để về mặc định.

## Yêu cầu

Windows 10 hoặc 11 có Microsoft Edge WebView2 Runtime (có sẵn trên Windows 11 và Windows 10 đã cập nhật).

## Google OAuth

Trong **Cài đặt**:

1. Chọn `oauth_client.json` loại Desktop app.
2. Nhấn **Đăng nhập Google**.
3. Tài khoản phải có quyền Editor với bảng tính được dán link.

Token được lưu riêng tại:

```text
%APPDATA%\Import Localize\google_oauth_token.json
```

## Phát triển và build

Cần **Go 1.27+**. Giao diện là HTML, CSS và JavaScript trong `go/frontend`, không cần bước build riêng.

```powershell
cd F:\Codes\Import_Localize\go
go run ./cmd/release
```

Lệnh này chạy `go vet`, toàn bộ test, build bản Windows, tự kiểm tra EXE rồi tạo ZIP và tệp SHA-256 trong `release/v<phiên bản>/`. Đổi phiên bản tại `Version` trong `go/internal/config/config.go`.

Xem giao diện trong trình duyệt với bảng tính giả lập, không cần tài khoản Google (thư mục asset nên là bản sao, vì chiều Sheet → Unity ghi thật vào đó):

```powershell
go build -tags demo -o build/demo.exe . ; ./build/demo.exe 8790 D:\ban-sao-asset
```

| Thư mục | Nội dung |
|---|---|
| `go/internal/locale` | Đọc, ghi asset và các kiểm tra |
| `go/internal/sheets` | Đăng nhập Google và Google Sheets API |
| `go/internal/transfer` | Xem trước và ghi |
| `go/internal/update` | Cập nhật từ GitHub Releases |
| `go/app.go` | Các lệnh giao diện gọi |

## Cập nhật tự động

App kiểm tra bản mới trên GitHub Releases khi mở và cài tại **Cài đặt → Cập nhật**. Bản Python từ v1.33.0 cập nhật thẳng lên bản Go. Bản phát hành phải có `Import_Localize_v<phiên bản>.zip` và `Import_Localize_v<phiên bản>.zip.sha256.txt`; có thể đăng bằng `publish_github_release.ps1`.

## Duyệt bản sửa từ file

Mở **Kiểm tra dữ liệu → Duyệt bản sửa từ file…** để xem các đề xuất do Claude hoặc người khác xuất ra trước khi ghi.

1. Chọn đường dẫn file bản sửa. File chưa tồn tại cũng được; app tự đối chiếu khi file xuất hiện hoặc thay đổi. **Sao chép hướng dẫn cho Claude** chép định dạng và đường dẫn để dán vào đoạn chat review.
2. Chọn nơi áp dụng: **Unity** (thư mục locale đang chọn) hoặc **Google Sheet** (tab `upload_<mã>` của bảng tính đang mở).
3. Xem từng key **Thêm**, **Sửa** hoặc **Xóa** cùng nội dung trước và sau. Bỏ dấu ở mục không đồng ý, rồi bấm nút ghi.

File là CSV hoặc TSV UTF-8 có dòng tiêu đề, hoặc JSON là một danh sách object cùng tên trường:

| Cột | Nội dung |
|---|---|
| `language`, `term` | Mã ngôn ngữ và key. Bắt buộc |
| `new` | Toàn bộ câu sau khi sửa. Bắt buộc, trừ khi xóa |
| `action` | `change`, `add` hoặc `delete`. Có thể để trống khi sửa |
| `current` | Nội dung mà bản sửa dựa vào, để phát hiện đích đã đổi |
| `english`, `reason` | Câu gốc và lý do sửa |

- Mục cần xem lại không được chọn sẵn: đích khác `current`, bản sửa làm lệch placeholder hoặc thẻ, key chưa có mà không ghi `add`. Key trùng khác nội dung, key lặp trong file và ngôn ngữ không có trong đích thì không ghi được.
- App đọc lại đích ngay trước khi ghi và dừng nếu nội dung đã đổi. Ghi Unity có sao lưu và chỉ thay các key đã chọn. Ghi Sheet chỉ sửa các ô, dòng đã chọn; sau đó chạy **DG Dịch → Đồng bộ** trên Sheet.

## Kiểm tra mapping DG

Mở **Kiểm tra dữ liệu → Kiểm tra mapping**. App đọc toàn bộ `locale_*.asset` trong thư mục Unity locale và đối chiếu với mapping.json đã chọn. Khi chưa có đường dẫn mapping đã lưu, app tìm `data/mapping.json` trong thư mục Unity. Nút **Chọn mapping.json…** cho phép dùng bộ quy tắc khác.

- Nhấn **Kiểm tra mapping** để chạy offline. Hỗ trợ hợp đồng DG v2 (`schema_version: 2.0.0`); schema được đóng gói cùng app. App chỉ đọc mapping hiện hành, không chạy script trong `support`/`code`, không dùng mapping pending hay báo cáo lịch sử làm quy tắc.
- Bảng file hiển thị số phát hiện sai và số cần xem ngữ cảnh. Bấm file để lọc; bảng dưới chỉ rõ key và nội dung hiện tại của từng file. Ô có góc cam chứa comment: trỏ vào để xem mapping chuẩn và lý do của riêng ô đó. Chọn một dòng để xem đầy đủ nguồn và lý do. Có tìm kiếm, bộ lọc và nút hiện tất cả file.
- Kéo mép tiêu đề để chỉnh độ rộng cột. Văn bản dài tự xuống dòng trong cột. Hàng tự tăng chiều cao, giữ xuống dòng gốc; lọc kết quả không đặt lại độ rộng đã chỉnh.
- Vạch dọc trên tiêu đề và đường lưới hiện rõ ở cả hai bảng; kéo vạch để đổi độ rộng, nhấp đúp để về độ rộng ban đầu. **Căn lại cột** khôi phục mọi cột của cả hai bảng. Bảng file chừa đủ chiều cao cho các hàng đầu, không dồn các tiêu đề sát nhau.
- **Phóng to bảng** mở riêng vùng đối chiếu ra toàn màn hình, vẫn giữ tìm kiếm/bộ lọc, chọn key và nút **Gửi Desc lên Sheet**. Bấm **Thu gọn bảng (Esc)** hoặc nhấn Esc để trở lại cửa sổ và bố cục trước đó; độ rộng cột và dòng đang chọn được giữ. Có thể phóng lớn/thu nhỏ toàn cửa sổ bằng nút trên thanh tiêu đề.
- Cột cuối tự giãn tới mép phải khi bảng còn khoảng trống. Giữ **Shift + cuộn chuột** để cuộn ngang; cuộn chuột bình thường để cuộn dọc.
- Kết quả gộp theo key: mỗi key một dòng và **mỗi file đã chọn một cột tham chiếu**, theo đúng thứ tự danh sách, kể cả nhiều file cùng ngôn ngữ. Cuộn ngang để xem các cột còn lại. Ô có phát hiện được tô màu; cột cuối là mapping chuẩn/lý do. Lọc theo file vẫn giữ tham chiếu từ tất cả file khác. Nếu một file có nhiều ngôn ngữ hoặc nhiều bản ghi cùng key, ô của file đó hiển thị từng nội dung kèm ngôn ngữ/term. Phần chi tiết và tooltip giữ đầy đủ đường dẫn nguồn; phân biệt key không có trong file, file không đọc được và ô dịch trống.
- Bản dịch được đối chiếu với `locale_en.asset` cùng thư mục theo key. File lỗi được báo riêng; thiếu nguồn, nhiều nghĩa, biến thể có điều kiện hoặc biến đổi ngữ pháp cần người xem lại.
- Khớp thuật ngữ theo NFC, không phân biệt hoa/thường, giữ dấu, ranh giới từ và ưu tiên cụm dài. Alias của ngôn ngữ đích được chấp nhận trong câu, còn nhãn đứng riêng phải khớp đúng tên chuẩn. Dạng bị loại của một thuật ngữ được bỏ qua khi đó là tên đúng của thuật ngữ khác trong cùng câu; tag, placeholder và technical key được bảo vệ. Key là ngữ cảnh, không thay cả mô tả bằng tên. Có quy tắc key override và tên kỹ năng nâng cấp ` +`.
- **Sai mapping** là lỗi có đủ căn cứ. **Cần xem ngữ cảnh** chưa phải kết luận sai; câu không chứa nguyên văn thuật ngữ chuẩn có thể là biến đổi ngữ pháp hợp lệ. Ô chưa có mapping áp dụng không được coi là đã đúng. Đây là kiểm tra thuật ngữ theo dữ liệu mapping, không phải đánh giá toàn bộ chất lượng dịch hay suy luận nghĩa tự động.

Chọn các key cần xử lý, bấm **Gửi Desc lên Sheet** rồi chọn ngôn ngữ. App ghi `Wrong mapping` thẳng vào cột Desc của tab `upload_<mã>`, chỉ cho các phát hiện khớp bộ lọc đang chọn. **Kiểm tra độ dài bản dịch…** gửi `Text length` cho dòng vàng hoặc đỏ theo cùng cách. Sau đó chạy **DG Dịch → Đồng bộ** trên Sheet để cập nhật QA.

- Script của Sheet chỉ nhận Desc có đúng một nhãn, nên nhãn mới thay nhãn cũ của app. Ô có ghi chú khác được giữ nguyên và báo lại số lượng.
- App không lưu danh sách chờ. Lần ghi **Unity → Sheet** tiếp theo thay cả tab nên các Desc này tự mất; bản xem trước ghi rõ số Desc sẽ bỏ.

## Unity locale

### Kiểm tra và xóa duplicate key trong Unity locale

Chọn thư mục **Unity locale** rồi bấm **Kiểm tra dữ liệu → Kiểm tra key trùng trong asset…**. Cửa sổ kiểm tra quét tất cả asset phù hợp trong thư mục đó.

- Kiểm tra key giống chính xác, phân biệt hoa/thường, riêng trong từng asset. Key giống nhau ở các file ngôn ngữ khác nhau không bị coi là duplicate.
- Bảng kết quả chỉ rõ file, key, số bản ghi và số bản dư sẽ xóa. Chỉ so sánh **Term (key)** và các chuỗi trong **Languages**; bỏ qua New/Flags, mô tả, loại term, Languages_Touch và các trường phụ. Key nằm ở tiêu đề; mỗi bản hiển thị nội dung theo tên ngôn ngữ, không dùng JSON.
- Nếu key và Languages giống nhau, tự giữ bản đầu (bao gồm metadata nguyên bản của nó), không hỏi từng key dù cờ New khác nhau. Nội dung ngôn ngữ được so sánh chính xác, kể cả khoảng trắng, rich text và xuống dòng; chữ “new” nằm trong bản dịch vẫn là nội dung cần so sánh.
- Mỗi bản được đối chiếu theo dòng với Bản 1: dòng đỏ có dấu − là nội dung gốc, dòng xanh có dấu + là nội dung khác. Bật **Hiện toàn văn** để xem cả các dòng giống nhau. Đây chỉ là cách hiển thị, không sửa nội dung file.
- Nếu khác nội dung, **bấm trực tiếp khung nội dung hoặc tiêu đề** để chọn bản giữ; app tự chuyển đến key tiếp theo chưa chọn, bỏ qua nhóm giống nhau và nhóm đã xử lý. Menu **Giữ lại** cũng tự chuyển sau khi chọn. Khi đã chọn hết, giữ nguyên key cuối và bật **Xóa bản trùng**. Có thể bấm lại hàng cũ để xem hoặc đổi lựa chọn; bản đã chọn có viền cam và nhãn **ĐANG GIỮ BẢN NÀY**. Chưa chọn đủ thì chưa thể xóa.
- Bấm **Xóa bản trùng** để sao lưu và thực hiện. Kiểm tra hoặc đóng cửa sổ không làm thay đổi file. Chỉ xóa các đoạn YAML của bản ghi dư, giữ nguyên byte của bản được chọn và phần còn lại, BOM, xuống dòng, `.meta` và GUID.
- Asset thay đổi sau khi kiểm tra sẽ bị chặn; cần **Kiểm tra lại**. Sao lưu và khôi phục khi ghi lỗi dùng chung cơ chế dưới đây. Quay về Unity và Refresh sau khi hoàn tất.

### Quy tắc I2 và sao lưu

- **Sheet → Unity** hoạt động như I2 Replace: tạo lại `mTerms` và `mLanguages`: term không có trong tab sẽ bị xóa. Desc của tất cả key được xóa. Các cờ dịch được tạo lại giống I2 Replace.
- Giữ nguyên YAML của các trường có giá trị không đổi (kể cả dấu nháy, xuống dòng và cách ngắt dòng dài); term chuyển vị trí theo tab cũng giữ định dạng cũ. Chỉ ghi lại trường thay đổi hoặc term mới bằng YAML dạng Unity, tránh diff toàn bộ asset chỉ vì định dạng. Các cờ và mô tả vẫn được thay thế theo quy tắc I2.
- Cách ngắt dòng dài của trường mới có thể khác Unity, nhưng giá trị chuỗi sau đọc YAML được giữ nguyên.
- Key trùng được gộp; ô dịch không rỗng ở dòng sau thắng. Ô rỗng không ghi đè; `-` xóa bản dịch.
- Hỗ trợ các dòng specialization như `[Touch]`, `[Controller]`, tag `[i2s_…]`, rich text, placeholder, dấu ngoặc kép và xuống dòng. Không trim nội dung bản dịch.
- **Unity → Sheet** xuất theo `Spreadsheet_SortRows` và `Spreadsheet_SpecializationAsRows` trong asset. Với tab `upload_en`, key trùng chỉ giữ dòng đầu; chuyển ký tự `\n` thành xuống dòng như exporter của Dicegeon.
- Chỉ thay hai trường dữ liệu locale; giữ nguyên phần còn lại của asset, GUID, file `.meta`, tham chiếu và cấu hình Google/BGM.
- Trước khi ghi, kiểm tra lại nội dung file so với lúc xem trước. File đã thay đổi phải được xem trước lại.
- File cũ được lưu ở `%APPDATA%/Import Localize/unity_backups/<thời điểm-id>/`. Nút **Mở bản sao lưu** mở thư mục này. `manifest.json` ghi đường dẫn gốc và file `.bak` tương ứng; để khôi phục, đóng tác vụ đang chỉnh asset rồi chép nội dung `.bak` đè vào đúng đường dẫn gốc. `backup: null` nghĩa là file được tạo mới.
- Nếu ghi hàng loạt thất bại, ứng dụng cố khôi phục các file đã ghi và báo đường dẫn sao lưu. File bị ứng dụng khác sửa tiếp sẽ không bị tự động ghi đè khi khôi phục.

Phạm vi hỗ trợ: `LanguageSourceAsset` dạng Unity YAML text, cấu hình enum I2 của Dicegeon có TextMeshPro.
Không áp dụng cho Unity Localization Package, asset nhị phân hoặc các bảng mã term như `runtime_locale_term.asset`.
Không ghi vào Unity cùng lúc với thao tác lưu locale trong Unity. Sau khi ghi vẫn cần quy trình build AssetBundle của dự án để đưa bản dịch vào bản game phát hành.
